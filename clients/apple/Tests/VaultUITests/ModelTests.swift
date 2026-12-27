import Foundation
import Testing
@testable import VaultCLI
@testable import VaultUI

/// Clock is a time that a test moves.
final class Clock: @unchecked Sendable {
    var now = noon
}

/// FakeVault answers what a test gives it, and counts what it was asked to do.
actor FakeVault: VaultClient {
    nonisolated let isDemo = false
    nonisolated let source = "a test"
    nonisolated let biometrics: String? = nil
    var shown: Result<CheckedRequest, CommandFailure>
    var answer: CommandFailure?
    private(set) var did: [String] = []

    init(_ shown: CheckedRequest) { self.shown = .success(shown) }
    init(failing problem: String) { shown = .failure(CommandFailure(command: "show", status: 1, output: problem)) }

    func set(_ checked: CheckedRequest) { shown = .success(checked) }
    func fail(_ problem: String?) { answer = problem.map { CommandFailure(command: "approve", status: 1, output: $0) } }

    func overview() throws -> Overview { Overview(ledgers: [], open: [try shown.get().request]) }
    func show(_ id: String) throws -> CheckedRequest { try shown.get() }
    func approve(_ request: VaultRequest) throws -> Receipt {
        did.append("approve \(request.id)")
        if let answer { throw answer }
        return Receipt(title: "Given", message: "", steps: [], complete: false)
    }
    func refuse(_ id: String, reason: String) throws {
        did.append("refuse \(id): \(reason)")
        if let answer { throw answer }
    }
    func suspend(_ member: String, reason: String) {}
    func makeKeys(in directory: String) -> String { "" }
}

@MainActor
@Suite("Reviewing a request")
struct ReviewTests {
    let clock = Clock()

    private func review(_ vault: FakeVault, _ id: String = "r1") async -> ReviewModel {
        let review = ReviewModel(id: id, client: vault, now: { [clock] in clock.now })
        await review.check()
        return review
    }

    @Test("nothing can be approved before it was checked")
    func unchecked() async {
        let vault = FakeVault(sample())
        let review = ReviewModel(id: "r1", client: vault, now: { noon })
        #expect(!review.mayApprove)
        await review.approve()
        #expect(await vault.did == [])
    }

    @Test("an open request is approved once")
    func approve() async {
        let vault = FakeVault(sample())
        let review = await review(vault)
        #expect(review.mayApprove)
        await review.approve()
        await review.approve()
        #expect(await vault.did == ["approve r1"])
        guard case .approved = review.action else { Issue.record("\(review.action)"); return }
        #expect(!review.mayRefuse)
    }

    @Test("one with a problem never reaches telltale", arguments: ["not yet: the request settles at 2027-01-15T08:12:04Z", "a canary of acme/acme-aws-1 was used: x", "nobody approves their own request", ""])
    func problem(_ problem: String) async {
        let vault = FakeVault(sample(problem))
        let review = await review(vault)
        #expect(!review.mayApprove)
        await review.approve()
        #expect(await vault.did == [])
        #expect(review.mayRefuse)
    }

    @Test("one that closes while it is looked at can't be approved")
    func expires() async {
        let vault = FakeVault(sample(expires: 60))
        let review = await review(vault)
        #expect(review.mayApprove)
        clock.now = noon.addingTimeInterval(60)
        #expect(!review.mayApprove)
        await review.approve()
        await review.refuse(reason: "late")
        #expect(await vault.did == [])
    }

    @Test("telltale's own words are shown, and it has to be checked again")
    func failure() async {
        let vault = FakeVault(sample())
        let review = await review(vault)
        await vault.fail("Error: the Secure Enclave: exit status 1: unlock this Mac first")
        await review.approve()
        #expect(review.action == .failed("Error: the Secure Enclave: exit status 1: unlock this Mac first"))
        #expect(!review.mayApprove)
        await review.check()
        #expect(review.mayApprove)
    }

    @Test("a check that fails leaves nothing to approve")
    func failedCheck() async {
        let review = await review(FakeVault(failing: "too few witnesses cosigned the ledger"))
        #expect(review.checked == .failed("too few witnesses cosigned the ledger"))
        #expect(!review.mayApprove)
        #expect(!review.mayRefuse)
    }

    @Test("an answer about another request is refused")
    func otherRequest() async {
        let review = await review(FakeVault(sample()), "r2")
        #expect(review.checked == .failed("telltale was asked for request r2, and answered with r1"))
        #expect(!review.mayApprove)
    }

    @Test("a refusal has its reason, and ends it here")
    func refuse() async {
        let vault = FakeVault(sample())
        let review = await review(vault)
        await review.refuse(reason: "not during the freeze")
        #expect(await vault.did == ["refuse r1: not during the freeze"])
        #expect(review.action == .refused(reason: "not during the freeze"))
        #expect(!review.mayApprove)
    }

    @Test("what telltale has no source for is said, not made up")
    func unavailable() async {
        let review = await review(FakeVault(sample()))
        guard case .unavailable = review.context, case .unavailable = review.evidence else { Issue.record("\(review.context) \(review.evidence)"); return }
        let model = VaultModel(client: FakeVault(sample()), now: { noon })
        await model.reload()
        for (name, isUnavailable) in [("history", model.history.isUnavailable), ("shares", model.shares.isUnavailable), ("devices", model.devices.isUnavailable), ("enrolment", model.enrolment.isUnavailable), ("sign-in", model.signIn.isUnavailable)] {
            #expect(isUnavailable, "\(name)")
        }
        #expect(model.contexts.isEmpty)
    }
}

extension Loaded {
    var isUnavailable: Bool {
        if case .unavailable = self { return true }
        return false
    }
}

@MainActor
@Suite("Going around")
struct NavigationTests {
    @Test("the demo goes from a request to the approval and home")
    func demo() async {
        let model = VaultModel(client: DemoVault(now: { noon }), now: { noon })
        await model.reload()
        #expect(model.overview.value?.open.count == 2)
        model.open(.request(DemoVault.token))
        let review = model.review
        await review?.check()
        model.open(.evidence)
        model.back()
        #expect(model.path == [.request(DemoVault.token)])
        #expect(model.review === review, "it is still the same check")
        await review?.approve()
        #expect(review?.checked.value?.request.done == false)
        await review?.check()
        #expect(review?.checked.value?.phase(at: noon) == .done)
        model.home()
        await model.reload()
        #expect(model.overview.value?.open.map(\.id) == [DemoVault.release])
        #expect(model.review == nil)
    }

    @Test("one's own sign-in is confirmed, and then ended")
    func signIn() async {
        let model = VaultModel(client: DemoVault(now: { noon }), now: { noon })
        await model.reload()
        model.open(.signIn)
        await model.confirmSignIn()
        #expect(model.path == [.signIn, .signedIn])
        #expect(model.grant?.left(at: noon) == 1800)
        await model.endSignIn()
        #expect(model.path.isEmpty)
        #expect(model.signIn == .ready(nil))
    }

    @Test("a ledger that can't be read leaves nothing from before")
    func failure() async {
        let vault = FakeVault(sample())
        let model = VaultModel(client: vault, now: { noon })
        await model.reload()
        #expect(model.overview.value?.open.count == 1)
        await model.reload()
        let broken = VaultModel(client: FakeVault(failing: "connection refused"), now: { noon })
        await broken.reload()
        #expect(broken.overview == .failed("connection refused"))
        #expect(broken.readAt == nil)
    }
}

@Suite("Running telltale")
struct CommandTests {
    private func vault(_ program: URL) -> CLIVault {
        CLIVault(telltale: program, identity: URL(fileURLWithPath: "/keys/my identity.yaml"), helper: URL(fileURLWithPath: "/app/telltale-enclave"))
    }

    private func stub() throws -> CLIVault {
        vault(try #require(Bundle.module.url(forResource: "Fixtures", withExtension: nil)).appendingPathComponent("telltale-stub"))
    }

    private func arguments(_ run: (CLIVault) async throws -> Void) async throws -> [String] {
        let failure = await #expect(throws: CommandFailure.self) { try await run(try stub()) }
        #expect(failure?.status == 3)
        return failure?.output.split(separator: "\n", omittingEmptySubsequences: false).map(String.init) ?? []
    }

    @Test("everything is an argument of its own, and an ID is never an option")
    func arrays() async throws {
        let hostile = "$(touch x); --identity=other"
        let request = sample().request
        #expect(try await arguments { _ = try await $0.overview() } == ["vault", "log", "--identity=/keys/my identity.yaml", "--json", "--"])
        #expect(try await arguments { _ = try await $0.show("--help") } == ["vault", "show", "--identity=/keys/my identity.yaml", "--json", "--", "--help"])
        #expect(try await arguments { _ = try await $0.approve(request) } == ["vault", "approve", "--identity=/keys/my identity.yaml", "--", "r1"])
        #expect(try await arguments { try await $0.refuse("r1", reason: hostile) } == ["vault", "refuse", "--identity=/keys/my identity.yaml", "--reason=" + hostile, "--", "r1"])
        #expect(try await arguments { try await $0.suspend("acme/alice-iphone", reason: "lost") } == ["vault", "suspend", "--identity=/keys/my identity.yaml", "--reason=lost", "--", "acme/alice-iphone"])
        #expect(try await arguments { _ = try await $0.makeKeys(in: "/keys") } == ["vault", "keys", "--identity=/keys/my identity.yaml", "--enclave=/app/telltale-enclave", "--", "/keys"])
    }

    @Test("a program that isn't there says which")
    func missing() async throws {
        let failure = await #expect(throws: CommandFailure.self) { try await vault(URL(fileURLWithPath: "/nowhere/telltale")).overview() }
        #expect(failure?.output.contains("/nowhere/telltale did not start") == true)
    }

    @Test("output that isn't the JSON is an error with what it said")
    func unreadable() async throws {
        let error = await #expect(throws: (any Error).self) { try await vault(URL(fileURLWithPath: "/bin/echo")).overview() }
        #expect(error?.localizedDescription.contains("vault log") == true)
    }
}
