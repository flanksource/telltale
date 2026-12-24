// Specs for the pg_proxy trace kind end to end: a client speaks the postgres
// protocol to the exported proxy address, a fake server answers, and the
// statements land in a Mark window as sql_statements rows.

package pgproxy

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/telltale/pkg/tracing"
	tracesql "github.com/flanksource/telltale/pkg/tracing/sql"
	"github.com/flanksource/telltale/pkg/tracing/tracingtest"
)

// fakePostgres speaks just enough of the wire protocol to answer the messages
// a client sends: the recorder never interprets results, only the shape of the
// conversation. "fail" is answered with an ErrorResponse, INSERTs with a tag
// of one row, anything else with SELECT 3.
type fakePostgres struct{ listener net.Listener }

func proxyParams(raw string) json.RawMessage {
	var params map[string]any
	Expect(json.Unmarshal([]byte(raw), &params)).To(Succeed())
	params["target"] = map[string]string{"seam": "proxy"}
	value, err := json.Marshal(params)
	Expect(err).NotTo(HaveOccurred())
	return value
}

func startFakePostgres() *fakePostgres {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).ToNot(HaveOccurred())
	server := &fakePostgres{listener: listener}
	go server.serve()
	DeferCleanup(listener.Close)
	return server
}

func (f *fakePostgres) dsn() string {
	return "postgres://tester:s3cret@" + f.listener.Addr().String() + "/fixtures?sslmode=disable"
}

func (f *fakePostgres) serve() {
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *fakePostgres) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	backend := pgproto3.NewBackend(conn, conn)
	if _, err := backend.ReceiveStartupMessage(); err != nil {
		return
	}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if backend.Flush() != nil {
		return
	}
	for {
		msg, err := backend.Receive()
		if err != nil {
			return
		}
		switch msg := msg.(type) {
		case *pgproto3.Query:
			answer(backend, msg.String)
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Parse:
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Bind:
			backend.Send(&pgproto3.BindComplete{})
		case *pgproto3.Execute:
			backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
		case *pgproto3.Sync:
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Terminate:
			return
		}
		if backend.Flush() != nil {
			return
		}
	}
}

func answer(backend *pgproto3.Backend, sql string) {
	if strings.Contains(sql, "slow") {
		time.Sleep(600 * time.Millisecond)
	}
	switch {
	case sql == "fail":
		backend.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Message: `relation "missing" does not exist`})
	case strings.HasPrefix(sql, "INSERT"):
		backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("INSERT 0 1")})
	default:
		backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 3")})
	}
}

// pgClient is the captured process, reduced to the protocol it speaks.
type pgClient struct {
	conn     net.Conn
	frontend *pgproto3.Frontend
}

func dialProxy(addr string) *pgClient {
	conn, err := net.Dial("tcp", addr)
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(conn.Close)
	client := &pgClient{conn: conn, frontend: pgproto3.NewFrontend(conn, conn)}
	client.frontend.Send(&pgproto3.StartupMessage{
		ProtocolVersion: pgproto3.ProtocolVersionNumber,
		Parameters:      map[string]string{"user": "tester", "database": "fixtures"},
	})
	client.flushUntilReady()
	return client
}

func (c *pgClient) flushUntilReady() {
	Expect(c.frontend.Flush()).To(Succeed())
	Expect(c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
	for {
		msg, err := c.frontend.Receive()
		Expect(err).ToNot(HaveOccurred())
		if _, ready := msg.(*pgproto3.ReadyForQuery); ready {
			return
		}
	}
}

func (c *pgClient) query(sql string) {
	c.frontend.Send(&pgproto3.Query{String: sql})
	c.flushUntilReady()
}

func (c *pgClient) extended(sql string, params ...string) {
	c.frontend.Send(&pgproto3.Parse{Name: "s1", Query: sql})
	var values [][]byte
	for _, param := range params {
		values = append(values, []byte(param))
	}
	c.frontend.Send(&pgproto3.Bind{PreparedStatement: "s1", Parameters: values})
	c.frontend.Send(&pgproto3.Execute{})
	c.frontend.Send(&pgproto3.Sync{})
	c.flushUntilReady()
}

var _ = Describe("pg_proxy trace kind", func() {
	var env tracingtest.Env
	var server *fakePostgres

	BeforeEach(func() {
		env = tracingtest.NewEnv(map[string]tracing.TracePlugin{Kind: UnifiedKind(nil)})
		server = startFakePostgres()
	})

	start := func(params string) (*query.ManagedSession, map[string]string) {
		managed, err := env.Runtime.Start(dbcontext.New(), tracing.StartRequest{Kind: Kind, Params: proxyParams(params)})
		Expect(err).ToNot(HaveOccurred())
		tracingtest.Running(managed.Session())
		return managed, managed.Status().Exports
	}

	paramsFor := func(extra string) string {
		return fmt.Sprintf(`{"dsn": %q%s}`, server.dsn(), extra)
	}

	It("exports the environment that points a process at the proxy, without the password", func() {
		managed, exports := start(paramsFor(""))
		host, port, err := net.SplitHostPort(exports["PGHOST"] + ":" + exports["PGPORT"])
		Expect(err).ToNot(HaveOccurred())
		Expect(exports).To(And(
			HaveKeyWithValue("PGSSLMODE", "disable"), HaveKeyWithValue("PGDATABASE", "fixtures"),
			HaveKeyWithValue("PGUSER", "tester"), HaveLen(7),
		))
		for _, key := range []string{"GAVEL_DB_DSN", "DATABASE_URL"} {
			parsed, err := url.Parse(exports[key])
			Expect(err).ToNot(HaveOccurred(), key)
			Expect(parsed.Host).To(Equal(net.JoinHostPort(host, port)), key)
			Expect(parsed.Query().Get("sslmode")).To(Equal("disable"), key)
		}
		snapshot := managed.Session().Snapshot()
		Expect(snapshot.Handle).To(Equal(net.JoinHostPort(host, port)))
		Expect(fmt.Sprint(snapshot.Metadata)).ToNot(ContainSubstring("s3cret"))
		Expect(fmt.Sprint(snapshot.Metadata)).To(ContainSubstring(server.listener.Addr().String()))
	})

	It("reads its upstream from a named env and exports the proxied DSN under that name", func() {
		const name = "PG_PROXY_SPEC_APP_DSN"
		GinkgoT().Setenv(name, server.dsn())
		_, exports := start(`{"env": "` + name + `"}`)
		Expect(exports).To(HaveLen(8))
		parsed, err := url.Parse(exports[name])
		Expect(err).ToNot(HaveOccurred())
		Expect(parsed.Host).To(Equal(net.JoinHostPort(exports["PGHOST"], exports["PGPORT"])))
		Expect(exports[name]).To(Equal(exports["DATABASE_URL"]))
		dialProxy(parsed.Host).query("SELECT 1")
	})

	It("stores simple, extended and failing statements of a Mark window with their row counts", func() {
		managed, exports := start(paramsFor(`, "params": true, "connection": "orders"`))
		client := dialProxy(net.JoinHostPort(exports["PGHOST"], exports["PGPORT"]))
		client.query("SELECT id FROM before_window")
		before, err := env.Runtime.Mark(context.Background(), managed)
		Expect(err).ToNot(HaveOccurred())

		client.query("SELECT id FROM users")
		client.query("INSERT INTO users (id) VALUES (1)")
		client.extended("SELECT * FROM users WHERE id = $1", "42")
		client.query("fail")
		Eventually(func() int64 {
			through, err := env.Runtime.Mark(context.Background(), managed)
			Expect(err).ToNot(HaveOccurred())
			return through - before
		}).WithTimeout(10 * time.Second).Should(BeEquivalentTo(4))
		through, err := env.Runtime.Mark(context.Background(), managed)
		Expect(err).ToNot(HaveOccurred())

		ref := tracing.TraceRef{Kind: Kind, Stream: managed.Session().Snapshot().Events.Stream, AfterSeq: before, ToSeq: through}
		var rows []tracesql.StatementRow
		Expect(tracing.ReadRecords(context.Background(), env.Runtime, ref, func(row tracesql.StatementRow) error {
			rows = append(rows, row)
			return nil
		})).To(Succeed())

		Expect(rows).To(HaveLen(4))
		Expect(rows[0]).To(And(
			HaveField("SQL", "SELECT id FROM users"), HaveField("Op", "SELECT"), HaveField("Tables", []string{"users"}),
			HaveField("Rows", BeEquivalentTo(3)), HaveField("Connection", "orders"), HaveField("Driver", "postgres"),
			HaveField("Error", BeEmpty()),
		))
		Expect(rows[1]).To(And(HaveField("Op", "INSERT"), HaveField("Rows", BeEquivalentTo(1))))
		Expect(rows[2]).To(And(HaveField("SQL", "SELECT * FROM users WHERE id = $1"), HaveField("Args", []any{"42"})))
		Expect(rows[3]).To(And(
			HaveField("Error", ContainSubstring(`relation "missing" does not exist`)), HaveField("Rows", BeEquivalentTo(-1)),
		))

		summary, err := env.Runtime.Summarize(context.Background(), ref)
		Expect(err).ToNot(HaveOccurred())
		Expect(summary).To(And(HaveKeyWithValue("statements", 4), HaveKeyWithValue("errors", 1), HaveKeyWithValue("by_op", HaveKeyWithValue("INSERT", 1))))
	})

	It("leaves out bind values unless params is set", func() {
		managed, exports := start(paramsFor(""))
		dialProxy(net.JoinHostPort(exports["PGHOST"], exports["PGPORT"])).extended("SELECT * FROM secrets WHERE token = $1", "hunter2")
		managed.Session().Stop("spec")
		rows := env.Rows(tracingtest.Ended(managed.Session()))
		Expect(rows).To(HaveLen(1))
		Expect(rows[0]["args"]).To(BeNil())
	})

	It("stops storing at maxStatements, warns and flags the report truncated", func() {
		managed, exports := start(paramsFor(`, "maxStatements": 2`))
		client := dialProxy(net.JoinHostPort(exports["PGHOST"], exports["PGPORT"]))
		for range 4 {
			client.query("SELECT 1")
		}
		managed.Session().Stop("spec")
		info := tracingtest.Ended(managed.Session())
		Expect(env.Rows(info)).To(HaveLen(2))
		Expect(info.Warning).To(ContainSubstring("maxStatements=2"))
		Expect(string(info.Summary)).To(ContainSubstring(`"truncated":true`))
	})

	It("stores only statements that ran for minDuration, which alone count toward maxStatements", func() {
		managed, exports := start(paramsFor(`, "minDuration": "500ms", "maxStatements": 1`))
		client := dialProxy(net.JoinHostPort(exports["PGHOST"], exports["PGPORT"]))
		client.query("SELECT 1")
		client.query("fail")
		client.query("SELECT slow FROM users")
		managed.Session().Stop("spec")
		info := tracingtest.Ended(managed.Session())
		rows := env.Rows(info)
		Expect(rows).To(HaveLen(1))
		Expect(rows[0]).To(HaveKeyWithValue("sql", "SELECT slow FROM users"))
		Expect(string(info.Summary)).To(And(ContainSubstring(`"statements":1`), Not(ContainSubstring("truncated"))))
	})

	It("stores a failed connection whatever the minDuration", func() {
		closed, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		Expect(closed.Close()).To(Succeed())
		managed, exports := start(`{"dsn": "postgres://` + closed.Addr().String() + `/db", "minDuration": "1h"}`)
		conn, err := net.Dial("tcp", net.JoinHostPort(exports["PGHOST"], exports["PGPORT"]))
		Expect(err).ToNot(HaveOccurred())
		_, err = io.ReadAll(conn)
		Expect(err).ToNot(HaveOccurred())
		managed.Session().Stop("spec")
		rows := env.Rows(tracingtest.Ended(managed.Session()))
		Expect(rows).To(HaveLen(1))
		Expect(rows[0]).To(HaveKeyWithValue("error", ContainSubstring("dial ")))
	})

	It("refuses TLS negotiation as the protocol expects and still connects", func() {
		_, exports := start(paramsFor(""))
		conn, err := net.Dial("tcp", net.JoinHostPort(exports["PGHOST"], exports["PGPORT"]))
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(conn.Close)

		request := make([]byte, 8)
		binary.BigEndian.PutUint32(request[:4], 8)
		binary.BigEndian.PutUint32(request[4:], sslRequestCode)
		_, err = conn.Write(request)
		Expect(err).ToNot(HaveOccurred())
		Expect(conn.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
		answer := make([]byte, 1)
		_, err = io.ReadFull(conn, answer)
		Expect(err).ToNot(HaveOccurred())
		Expect(answer[0]).To(Equal(byte('N')))

		client := &pgClient{conn: conn, frontend: pgproto3.NewFrontend(conn, conn)}
		client.frontend.Send(&pgproto3.StartupMessage{
			ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: map[string]string{"user": "tester", "database": "fixtures"},
		})
		client.flushUntilReady()
	})

	It("closes its listener and connections when the session ends", func() {
		managed, exports := start(paramsFor(""))
		addr := net.JoinHostPort(exports["PGHOST"], exports["PGPORT"])
		client := dialProxy(addr)
		managed.Session().Stop("spec")
		Expect(tracingtest.Ended(managed.Session()).Error).To(BeEmpty())

		Expect(client.conn.SetReadDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		_, err := client.frontend.Receive()
		Expect(err).To(HaveOccurred())
		_, err = net.DialTimeout("tcp", addr, time.Second)
		Expect(err).To(HaveOccurred())
	})

	DescribeTable("refuses params statically, reading no environment",
		func(params, wantErr string) {
			plugin, ok := env.Runtime.Kinds.Get(Kind)
			Expect(ok).To(BeTrue())
			Expect(plugin.ValidateParams(proxyParams(params))).To(MatchError(ContainSubstring(wantErr)))
		},
		Entry("a non-postgres scheme", `{"dsn": "mysql://localhost/db"}`, "postgres://"),
		Entry("an env that is not a variable name", `{"dsn": "postgres://h/db", "env": "FIN-DB"}`, "not an environment variable name"),
		Entry("an export that is not a variable name", `{"dsn": "postgres://h/db", "export": ["ORDERS-DSN"]}`, "not an environment variable name"),
		Entry("a listen address without a port", `{"dsn": "postgres://h/db", "listen": "127.0.0.1"}`, "host:port"),
		Entry("a blank connection label", `{"dsn": "postgres://h/db", "connection": " "}`, "connection"),
		Entry("a minDuration that is not a duration", `{"dsn": "postgres://h/db", "minDuration": "soon"}`, `minDuration "soon"`),
		Entry("a non-positive maxStatements", `{"dsn": "postgres://h/db", "maxStatements": -1}`, "maxStatements"),
	)

	DescribeTable("accepts an upstream from the environment statically and refuses its start when it is unset",
		func(params, wantErr string) {
			GinkgoT().Setenv("GAVEL_DB_DSN", "")
			GinkgoT().Setenv("DATABASE_URL", "")
			plugin, ok := env.Runtime.Kinds.Get(Kind)
			Expect(ok).To(BeTrue())
			Expect(plugin.ValidateParams(proxyParams(params))).To(Succeed())
			_, err := env.Runtime.Start(dbcontext.New(), tracing.StartRequest{Kind: Kind, Params: proxyParams(params)})
			Expect(err).To(MatchError(ContainSubstring(wantErr)))
		},
		Entry("no upstream anywhere", `{}`, "GAVEL_DB_DSN"),
		Entry("an unset $VAR", `{"dsn": "$PG_PROXY_UNSET_VAR"}`, "sql proxy dsn: $PG_PROXY_UNSET_VAR is not set"),
		Entry("an unset $VAR inside the DSN", `{"dsn": "postgres://u@127.0.0.1:${PG_PROXY_UNSET_PORT}/db"}`, "$PG_PROXY_UNSET_PORT is not set"),
		Entry("an unset named env, never replaced by DATABASE_URL", `{"env": "PG_PROXY_UNSET_ENV"}`, "$PG_PROXY_UNSET_ENV is not set"),
	)

	It("binds the address it is given, refusing one that is taken, and exports only the variables it names", func() {
		taken, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(taken.Close)
		_, err = env.Runtime.Start(dbcontext.New(), tracing.StartRequest{Kind: Kind, Params: proxyParams(paramsFor(`, "listen": "` + taken.Addr().String() + `"`))})
		Expect(err).To(MatchError(ContainSubstring("sql proxy listen " + taken.Addr().String())))

		free, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).ToNot(HaveOccurred())
		address := free.Addr().String()
		Expect(free.Close()).To(Succeed())
		_, exports := start(paramsFor(`, "listen": "` + address + `", "env": "ORDERS_DSN", "export": ["ORDERS_DSN", "ORDERS_URL"]`))
		Expect(exports).To(HaveLen(2))
		parsed, err := url.Parse(exports["ORDERS_URL"])
		Expect(err).ToNot(HaveOccurred())
		Expect(parsed.Host).To(Equal(address))
		Expect(exports["ORDERS_DSN"]).To(Equal(exports["ORDERS_URL"]))
		dialProxy(address).query("SELECT 1")
	})

	It("resolves a $VAR reference, then GAVEL_DB_DSN, then DATABASE_URL", func() {
		GinkgoT().Setenv("PG_PROXY_SPEC_DSN", "postgres://expanded/db")
		GinkgoT().Setenv("GAVEL_DB_DSN", "postgresql://primary/db")
		GinkgoT().Setenv("DATABASE_URL", "postgres://fallback/db")
		for declared, host := range map[string]string{"$PG_PROXY_SPEC_DSN": "expanded", "": "primary"} {
			dsn, err := resolveDSN(Options{DSN: declared})
			Expect(err).ToNot(HaveOccurred())
			Expect(dsn.Host).To(Equal(host))
		}
		dsn, err := resolveDSN(Options{Env: "PG_PROXY_SPEC_DSN"})
		Expect(err).ToNot(HaveOccurred())
		Expect(dsn.Host).To(Equal("expanded"))
		GinkgoT().Setenv("GAVEL_DB_DSN", "")
		dsn, err = resolveDSN(Options{})
		Expect(err).ToNot(HaveOccurred())
		Expect(dsn.Host).To(Equal("fallback"))
		Expect(upstreamAddr(dsn)).To(Equal("fallback:5432"))
	})
})
