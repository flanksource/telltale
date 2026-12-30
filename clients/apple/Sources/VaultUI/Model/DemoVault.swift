import Foundation

/// DemoVault is made up, for previews, tests and --demo. The app says so on
/// every screen while it is on.
public actor DemoVault: QuietVault {
    public nonisolated let isDemo = true
    public nonisolated let source = "sample data"
    public nonisolated let biometrics: String? = Wording.device == "Mac" ? "Touch ID" : "Face ID"

    public nonisolated var administration: (any AdministrationClient)? { DemoAdministration() }

    public static let token = "demo-token", release = "demo-release", canary = "demo-canary"

    private let start: Date
    private let now: @Sendable () -> Date
    private var requests: [String: CheckedRequest] = [:]
    private var isSignInOpen = true

    public init(now: @escaping @Sendable () -> Date = { Date() }) {
        self.now = now
        start = now()
        requests = Self.samples(at: start)
    }

    private static func samples(at start: Date) -> [String: CheckedRequest] {
        let settles = start.addingTimeInterval(724)
        let all = [
            CheckedRequest(request: VaultRequest(
                id: token, secret: "github-app-key", operation: "github-token", input: ["repository": .string("deploy")], reason: "Deploy v1.4.0 to staging",
                by: "acme/deploy-job", executor: "acme/acme-aws-1", expires: start.addingTimeInterval(58 * 60),
                agreed: ["partner-people": ["carol-iphone"], "clouds": ["acme-aws-1", "partner-aws"]])),
            CheckedRequest(request: VaultRequest(
                id: release, secret: "package-signing-key", operation: "sign-release", input: ["version": .string("v1.4.0")], reason: "Release telltale v1.4.0",
                by: "acme/release-job", executor: "acme/acme-aws-1", expires: settles.addingTimeInterval(3600)),
                problem: "not yet: the request settles at \(ISO8601DateFormatter().string(from: settles))"),
            CheckedRequest(request: VaultRequest(
                id: canary, secret: "github-app-key", operation: "github-token", input: ["repository": .string("deploy")], reason: "Deploy v1.3.9 to staging",
                by: "acme/deploy-job", executor: "acme/acme-aws-2", expires: start.addingTimeInterval(20 * 60)),
                problem: "a canary of acme/acme-aws-2 was used: arn:aws:secretsmanager:us-east-1:222222222222:secret:backup-root-key"),
        ]
        return Dictionary(uniqueKeysWithValues: all.map { ($0.request.id, $0) })
    }

    public func overview() -> Overview {
        let open = [Self.token, Self.release].compactMap { requests[$0]?.request }.filter { !$0.done && $0.refused.isEmpty }
        let trip = Trip(vault: "acme/acme-aws-2", canary: "backup-root-key", event: "GetSecretValue", who: "role/build-agent", when: start.addingTimeInterval(-9960))
        return Overview(ledgers: [LedgerHead(origin: "telltale-vault/test/acme", size: 4218, root: "demo"), LedgerHead(origin: "telltale-vault/test/partner", size: 1961, root: "demo")],
                        secrets: ["github-app-key": 3, "package-signing-key": 1, "payments-api-key": 7], open: open, waiting: open.map(\.id), trips: ["demo-trip": trip])
    }

    public func glance() -> Glance { .read(overview()) }

    public func show(_ id: String) throws -> CheckedRequest {
        guard let checked = requests[id] else { throw Unavailable("The demo has no request \(id).") }
        return checked
    }

    public func approve(_ request: VaultRequest) throws -> Receipt {
        guard var checked = requests[request.id], checked.mayApprove(at: now()) else { throw Unavailable("The demo can’t approve this.") }
        checked.request.agreed["acme-people"] = ["alice-mac"]
        checked.request.done = true
        requests[request.id] = checked
        let at = now()
        return Receipt(title: "You were the last one needed", message: "The deploy job has its token. It never saw the GitHub App key, and neither did you.",
                       steps: [.init("Your approval recorded", at: at), .init("Your share sent to acme-aws-1", at: at.addingTimeInterval(1)), .init("Token issued, secret cleared", at: at.addingTimeInterval(4))], complete: true)
    }

    public func refuse(_ id: String, reason: String) {
        requests[id]?.request.refused["acme/alice-mac"] = reason
    }

    public func suspend(_ member: String, reason: String) {}

    public func makeKeys(in directory: String) -> String { "signKey: made up, for the demo\nshareKey: made up, for the demo\n" }

    public func context(of request: VaultRequest) -> RequestContext {
        let agreed = request.agreed
        let people = HolderGroup("Acme people", need: 1, members: ["alice-iphone", "alice-mac", "bob-iphone"], agreed: agreed["acme-people"] ?? [], you: "alice-mac", note: "Needs you or Bob")
        let clouds = HolderGroup("Clouds", need: 2, members: ["acme-aws-1", "acme-aws-2", "partner-aws"], agreed: agreed["clouds"] ?? [], note: "2 of 3 vaults")
        if request.id == Self.release {
            return RequestContext(groups: [people, clouds], version: 1, asked: start.addingTimeInterval(724 - 1200), settles: start.addingTimeInterval(724))
        }
        let partner = HolderGroup("Partner people", need: 1, members: ["carol-iphone", "dan-mac"], agreed: agreed["partner-people"] ?? [], note: "Carol")
        return RequestContext(groups: [people, partner, clouds], permits: "Read contents", version: 3, asked: start.addingTimeInterval(-120))
    }

    public func evidence(for request: VaultRequest) -> Evidence {
        Evidence(observers: [.init("Partner’s observer", independent: true, at: start.addingTimeInterval(-180)), .init("Acme’s observer", independent: false, at: start.addingTimeInterval(-240))], checks: [
            .init("Identity", "AWS confirms the account, role and machine", passed: true),
            .init("Software", "Runs v1.0.0, which both sides accept", passed: true),
            .init("Key policy", "Only that release can use the vault’s key", passed: true),
            .init("Permanent logs", "Nobody can delete them for a year", passed: true),
            .init("Complete logs", "Recording is on, with no gap in the signed chain", passed: true),
            .init("Canaries", "None used, and the test one showed up in the log", passed: true),
        ])
    }

    public func history() -> [PastRequest] {
        [
            PastRequest("1", .aws, "Your AWS inventory sign-in", "You confirmed at 11:40", .ended, isRecent: true),
            PastRequest("2", .github, "GitHub token for deploy", "A canary was used on acme-aws-2", .refused, request: Self.canary, isRecent: true),
            PastRequest("3", .kubernetes, "Sign in to production", "Restart pods, 30 min", .you),
            PastRequest("4", .aws, "AWS inventory", "List instances, 10 min", .you),
            PastRequest("5", .googleCloud, "Project admin", "acme-billing, 45 min", .together("You and Bob")),
            PastRequest("6", .postgres, "Orders database", "Read only, 20 min", .you),
            PastRequest("7", .github, "Join the support team", "Your own account, 30 min", .you),
            PastRequest("8", .cloudflare, "Migrate a database", "From the deploy job", .automatic),
            PastRequest("9", .mcp, "Search the docs", "One tool, read only", .automatic),
            PastRequest("10", .claude, "Writing assistant", "One model, 1 hour", .you),
            PastRequest("11", .openai, "Index the docs", "From the docs job", .automatic),
            PastRequest("12", .http, "Read invoices", "billing.example, 15 min", .you),
        ]
    }

    public func shares() -> [SecretShares] {
        func people(_ need: Int, _ members: [String]) -> HolderGroup { HolderGroup("Acme people", need: need, members: members, you: "alice-mac") }
        let partner = HolderGroup("Partner", need: 1, members: ["carol-iphone", "dan-mac"])
        let clouds = HolderGroup("Clouds", need: 2, members: ["acme-aws-1", "acme-aws-2", "partner-aws"])
        return [
            SecretShares("github-app-key", version: 3, use: "Issues GitHub tokens that expire", groups: [people(1, ["alice-mac", "alice-iphone", "bob-iphone"]), partner, clouds]),
            SecretShares("package-signing-key", version: 1, use: "Signs releases, after a 20 minute wait", groups: [people(2, ["alice-mac", "bob-iphone", "erin-mac"]), clouds]),
            SecretShares("payments-api-key", version: 7, use: "Makes calls to one payments address", groups: [people(1, ["alice-mac", "bob-iphone"]), partner, clouds]),
        ]
    }

    public func devices() -> [Device] {
        [
            Device("acme/alice-mac", .mac, isThis: true, note: "This device. Keys are in the Secure Enclave, behind Touch ID."),
            Device("acme/alice-iphone", .phone, isThis: false, note: "Face ID. It can’t approve what was asked from it."),
        ]
    }

    public func enrolment() -> Enrolment {
        Enrolment(organization: "Acme", words: ["harbor", "violin", "copper", "meadow", "lantern", "orbit"], signed: 1, need: 2)
    }

    public func signIn() -> SignIn? {
        guard isSignInOpen else { return nil }
        return SignIn(id: "demo-sign-in", service: .kubernetes, target: "production", permits: "Read logs and restart pods in orders", device: "Alice’s Mac, just now", reason: "Checkout fails for order 1042", minutes: 30)
    }

    public func confirm(_ signIn: SignIn) -> SignInGrant {
        isSignInOpen = false
        let at = now()
        return SignInGrant(signIn: signIn, confirmed: at, issued: at.addingTimeInterval(1), ends: at.addingTimeInterval(Double(signIn.minutes) * 60))
    }

    public func end(_ grant: SignInGrant) {}
}

/// DemoAdministration is made up too. Nobody ever answers its invite.
struct DemoAdministration: AdministrationClient {
    func administrators() -> Administration {
        Administration(organization: "acme", admins: [.init("alice", person: "alice", me: true), .init("bob", person: "bob"), .init("carla", person: "carla")], need: 1,
                       cautions: ["Any administrator can remove the others, also from a stolen device."])
    }
    func words() -> InviteWords { InviteWords(words: "harbor violin copper", link: "telltale-vault:join?hub=https%3A%2F%2Fhub.example.com&words=harbor+violin+copper") }
    func invite(_ words: String, name: String, person: String) async throws -> NewAdministrator {
        try await Task.sleep(for: .seconds(600))
        throw Unavailable("Nobody joins the demo.")
    }
    func review(_ change: AdministratorChange) -> ChangeReview {
        ChangeReview(changes: change.remove.map { ["Removes \($0), who is \($0)."] } ?? ["Has \(change.need ?? 1) people sign from then on, and not 1."], cautions: [])
    }
    func administer(_ change: AdministratorChange) -> ChangeResult { ChangeResult(id: "demo") }
    func waiting() -> [WaitingChange] {
        [WaitingChange(id: "demo", kind: "administrators", reason: "Dan joins the team", changes: ["Adds dan, who is dan."], signed: ["acme/bob"], waits: "1 of the 2 administrators that acme needs signed it", canSign: true)]
    }
    func sign(_ id: String) -> ChangeResult { ChangeResult(id: id) }
}
