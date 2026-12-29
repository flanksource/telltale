import Foundation
import Testing
@testable import VaultUI

/// FakeAdministration has somebody join when a test says so.
actor FakeAdministration: AdministrationClient {
    var administration = Administration(organization: "acme", admins: [.init("alice", person: "alice", me: true)], need: 1)
    let newcomer = NewAdministrator(name: "bob", person: "bob", key: Data([4, 1]), accepts: Data([7]))
    private(set) var did: [String] = []
    var problem: String?
    var changes: [WaitingChange] = []
    private var isThere = false

    func join() { isThere = true }
    func fail(_ why: String?) { problem = why }
    func wait(for changes: [WaitingChange]) { self.changes = changes }

    func administrators() -> Administration { administration }
    func words() -> InviteWords { InviteWords(words: "abacus abdomen abide", link: "telltale-vault:join") }
    func invite(_ words: String, name: String, person: String) async throws -> NewAdministrator {
        did.append("invite \(words)")
        while !isThere {
            do { try await Task.sleep(for: .milliseconds(5)) } catch {
                did.append("stopped")
                throw error
            }
        }
        return newcomer
    }
    func review(_ change: AdministratorChange) throws -> ChangeReview {
        if let problem { throw Unavailable(problem) }
        return ChangeReview(changes: ["Adds bob, who is bob."])
    }
    func administer(_ change: AdministratorChange) -> ChangeResult {
        did.append("sign \(change.add?.name ?? change.remove ?? "")")
        return ChangeResult(id: "abc")
    }
    func waiting() -> [WaitingChange] { changes }
    func sign(_ id: String) -> ChangeResult {
        did.append("sign \(id)")
        return ChangeResult(id: id)
    }
}

@MainActor
@Suite("Changing administrators")
struct AdministratorsTests {
    let vault = FakeAdministration()

    private func until(_ model: AdministratorsModel, _ isRight: (AdministratorsModel.Step) -> Bool) async throws {
        for _ in 0..<200 where !isRight(model.step) { try await Task.sleep(for: .milliseconds(5)) }
        #expect(isRight(model.step), "\(model.step)")
    }

    @Test("asks whether the right person joined, and signs only what was shown")
    func add() async throws {
        let model = AdministratorsModel(client: vault)
        await model.invite(name: "bob", person: "bob")
        #expect(model.step == .inviting(InviteWords(words: "abacus abdomen abide", link: "telltale-vault:join"), name: "bob"))
        await model.sign()
        await vault.join()
        try await until(model) { $0 == .joined(vault.newcomer) }
        await model.sign()
        #expect(await vault.did == ["invite abacus abdomen abide"], "nothing is signed before it was shown")
        let change = AdministratorChange(add: vault.newcomer)
        await model.review(change)
        #expect(model.step == .review(change, ChangeReview(changes: ["Adds bob, who is bob."])))
        await model.sign()
        #expect(model.step == .done(ChangeResult(id: "abc")))
        #expect(await vault.did.last == "sign bob")
    }

    @Test("stops an invite when somebody leaves it")
    func stop() async throws {
        let model = AdministratorsModel(client: vault)
        await model.invite(name: "bob", person: "bob")
        try await Task.sleep(for: .milliseconds(30))
        model.close()
        for _ in 0..<200 {
            if await vault.did.last == "stopped" { break }
            try await Task.sleep(for: .milliseconds(5))
        }
        #expect(await vault.did.last == "stopped")
        #expect(model.step == .list && model.problem == nil)
    }

    @Test("keeps what it knows when a read is stopped, and starts one invite at a time")
    func stopped() async throws {
        let model = AdministratorsModel(client: vault)
        await model.reload()
        let reading = Task { await model.reload() }
        reading.cancel()
        await reading.value
        #expect(model.administration.value?.admins.map(\.name) == ["alice"])
        async let first: Void = model.invite(name: "bob", person: "bob")
        async let second: Void = model.invite(name: "bob", person: "bob")
        _ = await (first, second)
        try await Task.sleep(for: .milliseconds(50))
        #expect(await vault.did.filter { $0.hasPrefix("invite") }.count == 1)
        model.close()
    }

    @Test("goes back to what was there when something is refused")
    func refuse() async {
        let model = AdministratorsModel(client: vault)
        await vault.fail("bob is a member's name")
        await model.review(AdministratorChange(remove: "bob"))
        #expect(model.step == .list && model.problem == "bob is a member's name")
    }

    @Test("signs no waiting change that it can't show, or that it did not show")
    func waiting() async {
        let good = WaitingChange(id: "good", kind: "administrators", canSign: true), bad = WaitingChange(id: "bad", kind: "policy", canSign: false)
        await vault.wait(for: [good, bad])
        let model = AdministratorsModel(client: vault)
        await model.sign(good)
        await model.look()
        await model.sign(bad)
        #expect(await vault.did.isEmpty)
        await model.sign(good)
        #expect(await vault.did == ["sign good"])
    }

    @Test("reads what the core writes")
    func json() throws {
        let is_ = try VaultJSON.decode(Administration.self, from: Data(#"{"organization":"acme","admins":[{"name":"alice","person":"alice","me":true},{"name":"bob","person":"bob"}],"need":1,"cautions":["Any"]}"#.utf8))
        #expect(is_.me?.name == "alice" && is_.people == 2)
        let draft = try VaultJSON.decode([WaitingChange].self, from: Data(#"[{"id":"a","kind":"administrators","of":"acme","about":"alice, and 1","changes":["Adds bob, who is bob."],"signed":[],"waits":"1 of 2","canSign":true}]"#.utf8))
        #expect(draft[0].changes == ["Adds bob, who is bob."])
        let sent = try JSONSerialization.jsonObject(with: JSONEncoder().encode(AdministratorChange(add: vault.newcomer, need: 2))) as? [String: Any]
        #expect(sent?["need"] as? Int == 2 && (sent?["add"] as? [String: Any])?["key"] as? String == "BAE=")
    }
}
