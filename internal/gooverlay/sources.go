package gooverlay

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type hook struct {
	pkg, file, env, imports, enable string
}

func sources(ctx context.Context, opts Options, inv invocation, root string) (map[string]string, error) {
	files := map[string]string{}
	hooks := []hook{{"os/exec", "exec", SocketEnv, `"slices"; "strings"`, "telltaleReport = telltaleSend"}}
	if opts.HTTP {
		hooks = append(hooks, hook{"net/http", "http", HTTPEnv, `"fmt"`, ""})
	}
	if opts.SQL {
		hooks = append(hooks, hook{"database/sql", "sql", SQLEnv, "", ""})
	}
	if opts.Profile {
		hooks = append(hooks, hook{"runtime/pprof", "profile", ProfileEnv, `"bytes"; "runtime"; "internal/runtime/exithook"`, "telltaleProfile()"})
		if err := profileEntry(ctx, opts, inv, files); err != nil {
			return nil, err
		}
	}
	common, err := templates.ReadFile("report.go.txt")
	if err != nil {
		return nil, err
	}
	for _, h := range hooks {
		body, err := templates.ReadFile(h.file + ".go.txt")
		if err != nil {
			return nil, err
		}
		pkg := filepath.Join(root, h.pkg)
		replace := strings.NewReplacer("PACKAGE", filepath.Base(pkg), "IMPORTS", h.imports, "ENABLE", h.enable, "TELLTALE_SOCKET_ENV", h.env)
		files[filepath.Join(pkg, "telltale_report.go")] = replace.Replace(string(common)) + "\n" + string(body)
		if h.env == ProfileEnv {
			continue
		}
		name := h.file + ".go"
		if h.env == HTTPEnv {
			name = "client.go"
		}
		path := filepath.Join(pkg, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		source := string(raw)
		switch h.env {
		case SocketEnv:
			source, err = patch(source)
		case HTTPEnv:
			source, err = insert(source, "func (c *Client) do(req *Request) (retres *Response, reterr error) {", `
 if telltaleEnabled {
  defer func(req *Request, start time.Time) { telltaleHTTP(req, start, retres, reterr) }(req,time.Now())
 }
`)
		case SQLEnv:
			source, err = patchSQL(source)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		files[path] = source
	}
	return files, nil
}

func insert(source, anchor, extra string) (string, error) {
	if strings.Count(source, anchor) != 1 {
		return "", fmt.Errorf("want one %q", anchor)
	}
	return strings.Replace(source, anchor, anchor+extra, 1), nil
}

func patchSQL(source string) (string, error) {
	for _, receiver := range []string{"db *DB", "tx *Tx", "c *Conn", "s *Stmt"} {
		for _, op := range []string{"Exec", "Query"} {
			args, query := ", query string", "query"
			if receiver == "s *Stmt" {
				args, query = "", "s.query"
			}
			result := "Result"
			if op == "Query" {
				result = "*Rows"
			}
			signature := "func (" + receiver + ") " + op + "Context(ctx context.Context" + args + ", args ...any) "
			old := signature + "(" + result + ", error) {"
			if strings.Count(source, old) != 1 {
				return "", fmt.Errorf("want one %q", old)
			}
			source = strings.Replace(source, old, signature+"(_ "+result+", telltaleErr error) {\n if telltaleEnabled { defer func(start time.Time) { telltaleSQL("+query+",start,telltaleErr) }(time.Now()) }\n", 1)
		}
	}
	return source, nil
}
