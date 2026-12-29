#if os(macOS)
import Foundation
import Testing
@testable import VaultCLI
@testable import VaultUI

private let live = ProcessInfo.processInfo.environment["TELLTALE_VAULT_LIVE"]

/// The app's own client and models, with the real telltale and a network that
/// cmd/telltale-vault/app_test.go runs.
@MainActor
@Suite("A real network", .serialized, .enabled(if: live != nil))
struct LiveTests {
    static let telltale = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("../../../../.bin/telltale").standardizedFileURL

    private func identity(_ name: String) -> URL {
        URL(fileURLWithPath: live ?? "").appendingPathComponent(name.replacingOccurrences(of: "/", with: "-") + ".identity.yaml")
    }

    private func vault(_ name: String) -> CLIVault {
        CLIVault(telltale: Self.telltale, identity: identity(name))
    }

    /// Asks as a job does. telltale says the ID, and then gives up waiting.
    private func ask(_ name: String, _ operation: String, of secret: String = "github-app-key", input: String = "repository=deploy", reason: String) throws -> String {
        let text = String(decoding: try run(name, ["request", "--input=" + input, "--reason=" + reason, "--wait=1ms", "--", secret, operation]).said, as: UTF8.self)
        let words = text.split(whereSeparator: \.isWhitespace).map(String.init)
        return try #require(words.first { $0.count == 64 && $0.allSatisfy(\.isHexDigit) }, "\(text)")
    }

    private func run(_ name: String, _ arguments: [String]) throws -> (printed: Data, said: Data) {
        let process = Process(), printed = Pipe(), said = Pipe()
        process.executableURL = Self.telltale
        process.arguments = ["vault", "--identity=" + identity(name).path] + arguments
        (process.standardOutput, process.standardError) = (printed, said)
        try process.run()
        let output = (printed.fileHandleForReading.readDataToEndOfFile(), said.fileHandleForReading.readDataToEndOfFile())
        process.waitUntilExit()
        return output
    }

    /// Keeps what telltale printed in VAULT_RECORD, for Fixtures.
    private func record(_ file: String, _ name: String, _ arguments: [String]) throws {
        guard let folder = ProcessInfo.processInfo.environment["VAULT_RECORD"] else { return }
        try run(name, arguments).printed.write(to: URL(fileURLWithPath: folder).appendingPathComponent(file))
    }

    /// Checks until the request stands as wanted, as somebody who presses again.
    private func review(_ vault: CLIVault, _ id: String, until isRight: (Phase) -> Bool) async throws -> ReviewModel {
        let review = ReviewModel(id: id, client: vault)
        for _ in 0..<60 {
            await review.check()
            if let checked = review.checked.value, isRight(checked.phase(at: Date())) { return review }
            try await Task.sleep(for: .milliseconds(700))
        }
        Issue.record("\(id) is \(review.checked)")
        return review
    }

    @Test("a request goes from the list to a result")
    func approve() async throws {
        if ProcessInfo.processInfo.environment["TELLTALE_VAULT_SOFTWARE_KEYS"] == nil {
            #expect(try String(contentsOf: identity("partner/dan-mac"), encoding: .utf8).contains("enclave:"), "its keys are in the Secure Enclave")
        }
        let mac = vault("partner/dan-mac"), phone = vault("acme/alice-iphone")
        let id = try ask("acme/deploy-job", "github-token", reason: "deploy v1.4.0 \u{202E}now")
        let model = VaultModel(client: mac)
        await model.reload()
        let overview = try #require(model.overview.value, "\(model.overview)")
        #expect(overview.ledgers.map(\.organization) == ["acme", "partner"])
        #expect(overview.ledgers.allSatisfy { !$0.isProduction && $0.size > 0 })
        #expect(overview.secrets == ["github-app-key": 1, "release-key": 1])
        #expect(overview.events.map(\.vault) == ["acme/acme-aws-2"], "once, though each organization reports it")
        try record("log.json", "partner/dan-mac", ["log", "--json"])
        try await ScreenTests().draw(model, "30-live-main", ScreenTests.looks[0])
        #expect(overview.open.map(\.id) == [id])
        #expect(overview.open.first?.reason.plain == "deploy v1.4.0 ⟨U+202E⟩now")

        let mine = try await review(mac, id) { $0 == .open }
        #expect(mine.checked.value?.request.input == ["repository": .string("deploy")])
        try record("show-open.json", "partner/dan-mac", ["show", "--json", "--", id])
        model.open(.request(id))
        try await ScreenTests().draw(model, "31-live-review", ScreenTests.looks[0])
        await mine.approve()
        guard case .approved(let receipt) = mine.action else { Issue.record("\(mine.action)"); return }
        #expect(!receipt.complete, "nobody told the app whether it was the last")
        await mine.check()
        #expect(mine.checked.value?.request.done == false, "one side alone is not enough")
        #expect(mine.checked.value?.request.agreed["partner-people"] == ["dan-mac"])

        let theirs = try await review(phone, id) { $0 == .open }
        await theirs.approve()
        _ = try await review(mac, id) { $0 == .done }
        await model.reload()
        #expect(model.overview.value?.open.isEmpty == true)
    }

    @Test("a dangerous one settles first, and a device can't approve its own")
    func blocked() async throws {
        let mac = vault("partner/dan-mac")
        let release = try ask("acme/deploy-job", "sign-release", of: "release-key", input: "sha256=" + String(repeating: "a", count: 64), reason: "release")
        let settling = ReviewModel(id: release, client: mac)
        await settling.check()
        let phase = try #require(settling.checked.value?.phase(at: Date()))
        guard case .settling(let until) = phase else { Issue.record("\(settling.checked)"); return }
        #expect(abs(until.timeIntervalSinceNow) < 30)
        #expect(!settling.mayApprove)
        try record("show-settling.json", "partner/dan-mac", ["show", "--json", "--", release])

        let own = try await review(mac, try ask("partner/dan-mac", "github-token", reason: "mine")) { $0 == .blocked("nobody approves their own request") }
        #expect(!own.mayApprove)
        await #expect(throws: CommandFailure.self) { try await mac.approve(own.checked.value!.request) }
    }

    @Test("a refusal is recorded with its reason")
    func refuse() async throws {
        let mac = vault("partner/dan-mac")
        let id = try ask("acme/deploy-job", "github-token", reason: "deploy v1.4.1")
        let review = ReviewModel(id: id, client: mac)
        await review.check()
        await review.refuse(reason: "not during the freeze; $(id)")
        #expect(review.action == .refused(reason: "not during the freeze; $(id)"))
        #expect(try await mac.show(id).request.refused["partner/dan-mac"] == "not during the freeze; $(id)")
    }

    @Test("telltale's errors come through, and only an administrator suspends")
    func errors() async throws {
        let mac = vault("partner/dan-mac")
        let unknown = await #expect(throws: CommandFailure.self) { try await mac.show(String(repeating: "0", count: 64)) }
        #expect(unknown?.output.contains("the ledger has no request 0000") == true)
        let missing = await #expect(throws: CommandFailure.self) { try await vault("nobody").overview() }
        #expect(missing?.output.contains("no such file or directory") == true)
        await #expect(throws: CommandFailure.self) { try await mac.suspend("partner/carol-iphone", reason: "lost") }
        try await vault("partner/admin-1").suspend("partner/carol-iphone", reason: "lost")
    }
}
#endif
