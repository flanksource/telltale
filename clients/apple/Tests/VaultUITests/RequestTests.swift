import Foundation
import Testing
@testable import VaultUI

func fixture(_ name: String) throws -> Data {
    let folder = try #require(Bundle.module.url(forResource: "Fixtures", withExtension: nil))
    return try Data(contentsOf: folder.appendingPathComponent(name))
}

let noon = Date(timeIntervalSince1970: 1_800_000_000)

func sample(_ problem: String? = nil, expires: TimeInterval = 600, refused: [String: String] = [:], done: Bool = false) -> CheckedRequest {
    CheckedRequest(request: VaultRequest(id: "r1", secret: "github-app-key", operation: "github-token", input: ["repository": .string("deploy")], reason: "Deploy v1.4.0",
                                         by: "acme/deploy-job", executor: "acme/acme-aws-1", expires: noon.addingTimeInterval(expires), refused: refused, done: done), problem: problem)
}

@Suite("What telltale prints")
struct DecodingTests {
    @Test("show keeps everything that was signed, and why it is blocked")
    func show() throws {
        let checked = try VaultJSON.decode(CheckedRequest.self, from: fixture("show-blocked.json"))
        #expect(checked.problem == "the executor has not offered to do it")
        #expect(checked.request.operation == "github-token")
        #expect(checked.request.input == ["repository": .string("deploy")])
        #expect(checked.request.reason == "deploy v1.4.0")
        #expect(checked.request.refused == ["acme/admin": "not today"])
        #expect(checked.request.agreed.isEmpty)
        #expect(checked.request.expires == ISO8601DateFormatter().date(from: "2026-12-27T05:59:59Z"))
        #expect(!checked.mayApprove(at: .distantPast))
    }

    @Test("log and show, as a network of two organizations gave them")
    func recorded() throws {
        let log = try VaultJSON.decode(Overview.self, from: fixture("log.json"))
        #expect(log.ledgers.map(\.organization) == ["acme", "partner"])
        #expect(log.ledgers.map(\.size) == [20, 12])
        #expect(log.secrets == ["github-app-key": 1])
        #expect(log.trips.count == 2)
        #expect(log.events.map(\.vault) == ["acme/acme-aws-2"])
        let open = try VaultJSON.decode(CheckedRequest.self, from: fixture("show-open.json"))
        #expect(log.open.map(\.id) == [open.request.id])
        #expect(log.waiting == [open.request.id])
        #expect(open.request.agreed == ["clouds": ["acme-aws-1", "partner-aws"]])
        #expect(open.mayApprove(at: open.request.expires.addingTimeInterval(-1)))
        #expect(!open.mayApprove(at: open.request.expires))
        let settling = try VaultJSON.decode(CheckedRequest.self, from: fixture("show-settling.json"))
        #expect(settling.phase(at: .distantPast) == .settling(until: try #require(VaultJSON.date("2026-12-27T05:32:44Z"))))
    }

    @Test("a canary that two observers report is one event")
    func events() {
        let trip = Trip(vault: "acme/acme-aws-2", canary: "x", event: "e1", who: "role/a", when: noon)
        var later = trip
        (later.event, later.when) = ("e2", noon.addingTimeInterval(1))
        #expect(Overview(ledgers: [], trips: ["a": trip, "b": trip, "c": later]).events == [later, trip])
    }

    @Test("a missing part of a request is an error, not a default", arguments: ["id", "secret", "operation", "by", "executor", "expires", "done"])
    func missing(_ key: String) throws {
        var object = try #require(try JSONSerialization.jsonObject(with: fixture("show-blocked.json")) as? [String: Any])
        object[key] = nil
        let data = try JSONSerialization.data(withJSONObject: object)
        #expect(throws: DecodingError.self) { try VaultJSON.decode(CheckedRequest.self, from: data) }
    }

    @Test("a time can have parts of a second", arguments: ["2026-12-27T05:59:59Z", "2026-12-27T05:59:59.123456789Z", "2026-12-27T05:59:59.5+02:00"])
    func times(_ text: String) { #expect(VaultJSON.date(text) != nil) }

    @Test("input of any shape is shown in full")
    func inputs() throws {
        let value = try VaultJSON.decode([String: JSONValue].self, from: Data(#"{"a":[1,true,null],"b":{"path":"a/b"},"c":1042}"#.utf8))
        #expect(value["a"]?.text == "[1,true,null]")
        #expect(value["b"]?.text == #"{"path":"a/b"}"#)
        #expect(value["c"]?.text == "1042")
    }
}

@Suite("Where a request stands")
struct PhaseTests {
    static let settling = "not yet: the request settles at 2027-01-15T08:12:04Z"

    @Test("only a checked, open request without a problem can be approved")
    func open() {
        #expect(sample().phase(at: noon) == .open)
        #expect(sample().mayApprove(at: noon))
    }

    @Test("everything else can't", arguments: [
        (sample(settling), Phase.settling(until: ISO8601DateFormatter().date(from: "2027-01-15T08:12:04Z")!)),
        (sample("not yet: acme/acme-aws-1 has 1 of 2 observations"), .waiting("not yet: acme/acme-aws-1 has 1 of 2 observations")),
        (sample("a canary of acme/acme-aws-1 was used: x"), .canary("a canary of acme/acme-aws-1 was used: x")),
        (sample("nobody approves their own request"), .blocked("nobody approves their own request")),
        (sample(""), .blocked("")),
        (sample(expires: 0), .expired),
        (sample(expires: -1), .expired),
        (sample(refused: ["acme/acme-aws-1": "a canary"]), .refused(by: "acme/acme-aws-1", reason: "a canary")),
        (sample(done: true), .done),
    ])
    func blocked(_ checked: CheckedRequest, _ phase: Phase) {
        #expect(checked.phase(at: noon) == phase)
        #expect(!checked.mayApprove(at: noon))
    }

    @Test("a holder who refused doesn't stop the others")
    func othersRefuse() { #expect(sample(refused: ["acme/bob-iphone": "busy"]).mayApprove(at: noon)) }

    @Test("time passing never opens a request that was settling")
    func settled() { #expect(!sample(Self.settling, expires: 9_999_999).mayApprove(at: noon.addingTimeInterval(999_999))) }
}

@Suite("How a request reads")
struct WordingTests {
    static let digests = [String(repeating: "ab", count: 32), String(repeating: "cd", count: 32)]

    static func list(_ digests: String) -> VaultRequest {
        VaultRequest(id: "r1", secret: "release-key", operation: "sign-files", input: ["digests": .string(digests)], by: "acme/deploy-job", executor: "acme/acme-aws-1", expires: noon)
    }

    @Test("a list of digests has a row for each file")
    func files() {
        let request = Self.list("\(Self.digests[0])  app (arm64)\n\(Self.digests[1]) *telltale\n")
        #expect(request.title == "Sign files: 2 files")
        #expect(request.inputs.map(\.name) == ["File 1 of 2", "File 2 of 2"])
        #expect(request.inputs.map(\.value) == ["app (arm64), SHA-256 \(Self.digests[0])", "telltale, SHA-256 \(Self.digests[1])"])
    }

    @Test("a list that isn't one is shown as it was signed", arguments: ["abcd  app", "", "\(WordingTests.digests[0])  app\n\n", WordingTests.digests[0]])
    func noFiles(_ text: String) {
        #expect(Self.list(text).inputs.map(\.name) == ["digests"])
        #expect(Self.list(text).inputs.map(\.value) == [text.plain])
    }

    @Test("the title has the operation and its target")
    func title() {
        #expect(sample().request.title == "GitHub token for deploy")
        var other = sample().request
        (other.operation, other.input) = ("sign-release", [:])
        #expect(other.title == "Sign release")
    }

    @Test("operation, target and reason are there as they were signed")
    func facts() {
        let facts = Dictionary(uniqueKeysWithValues: sample().request.facts(nil, now: noon).map { ($0.name, $0.value) })
        #expect(facts["Operation"] == "github-token")
        #expect(facts["Repository"] == "deploy")
        #expect(facts["Reason"] == "Deploy v1.4.0")
        #expect(facts["Closes in"] == "10 minutes")
        #expect(facts["Can do"] == nil, "telltale doesn't say")
    }

    @Test("text of others can't hide or turn itself around")
    func hidden() {
        #expect("deploy\u{202E}yolped\u{200B}".plain == "deploy⟨U+202E⟩yolped⟨U+200B⟩")
        #expect("one\ntwo\u{7}".plain == "one ⏎ two⟨U+0007⟩")
        #expect("Zürich 東京".plain == "Zürich 東京")
    }

    @Test("a logo needs the service's name as a word")
    func services() {
        #expect(Service(operation: "github-token") == .github)
        #expect(Service(operation: "notgithub") == nil)
        #expect(Service(operation: "reshare") == nil)
        #expect(Logo.known == Set(Service.allCases))
    }
}

@Suite("Looks")
struct LookTests {
    @Test("text can be read in light and dark", arguments: [Palette.light, .dark])
    func contrast(_ p: Palette) {
        let pairs: [(String, Tone, Tone)] = [
            ("ink", p.ink, p.ground), ("quiet", p.quiet, p.ground), ("link", p.link, p.ground), ("danger", p.danger, p.ground), ("ink on panel", p.ink, p.panel), ("quiet on panel", p.panelQuiet, p.panel),
            ("tab", p.linkStrong, p.panel), ("button", p.buttonInk, p.button), ("strong", p.strongInk, p.strong), ("hero", p.heroInk, p.hero), ("hero quiet", p.heroQuiet, p.hero), ("hero danger", p.heroDanger, p.hero),
            ("alarm", Tone(0xffffff), p.alarm), ("approved", Tone(0xffffff), p.approved), ("yours", p.panelQuiet, p.yours), ("theirs", p.panelQuiet, p.theirs), ("danger on theirs", p.danger, p.theirs),
        ]
        for (name, text, ground) in pairs { #expect(text.contrast(with: ground) >= 4.5, "\(name)") }
        #expect(p.link.contrast(with: p.ground) >= 3)
        #expect(p.dash.contrast(with: p.ground) >= 3)
        #expect(p.ringDone.contrast(with: p.ringOpen) >= 2)
    }

    @Test("groups of a ring are further apart than the parts of one")
    func ring() {
        let parts = Ring<Never>.parts([HolderGroup("a", need: 1, members: []), HolderGroup("b", need: 2, members: ["x", "y"], agreed: ["x"])])
        #expect(parts.map(\.isDone) == [false, true, false])
        #expect(parts[1].from - parts[0].to > parts[2].from - parts[1].to)
        #expect(abs(parts[2].to - 354.5) < 0.01)
    }
}
