import Foundation
import VaultUI

/// PhoneVault is the vault of a phone that administrators enrolled.
struct PhoneVault: VaultClient {
    let member: PhoneMember
    /// Called when the keys are of no use any more.
    let ended: @MainActor @Sendable () -> Void

    var isDemo: Bool { false }
    var source: String { member.id }
    var biometrics: String? { PhoneKeys.biometrics }
    var administration: (any AdministrationClient)? { PhoneAdministration(vault: self) }

    func overview() async throws -> Overview {
        try VaultJSON.decode(Overview.self, from: await call("log"))
    }

    func show(_ id: String) async throws -> CheckedRequest {
        try VaultJSON.decode(CheckedRequest.self, from: await call("show", id))
    }

    func approve(_ request: VaultRequest) async throws -> Receipt {
        _ = try await call("approve", request.id, asking: "Approve \(request.operation.plain) with \(request.secret.plain)")
        return Receipt(
            title: "Your share is given",
            message: "This iPhone checked the request again, recorded your approval and sent your share. The vault acts once every group agrees.",
            steps: [.init("Your approval recorded"), .init("Your share sent to \(request.executor.plain)")], complete: false)
    }

    func refuse(_ id: String, reason: String) async throws {
        _ = try await call("refuse", id, reason: reason, asking: "Refuse request \(id.prefix(8))")
    }

    func suspend(_ member: String, reason: String) async throws {
        _ = try await call("suspend", member, reason: reason, asking: "Suspend \(member)")
    }

    func makeKeys(in directory: String) async throws -> String {
        throw Unavailable("This iPhone has its keys already.")
    }

    fileprivate func call(_ op: String, _ id: String = "", reason: String = "", with more: [String: Any] = [:], asking: String = "Use your vault") async throws -> Data {
        do {
            return try await Core.call(["op": op, "identity": member.identity, "id": id, "reason": reason].merging(more) { $1 }, keys: member.keys, reason: asking)
        } catch let error as KeysEnded {
            await ended()
            throw error
        }
    }
}

/// PhoneAdministration is the same phone, for who administers its vault.
struct PhoneAdministration: AdministrationClient {
    let vault: PhoneVault

    private var organization: String { vault.member.organization }

    func administrators() async throws -> Administration {
        try VaultJSON.decode(Administration.self, from: await vault.call("administrators"))
    }

    func words() async throws -> InviteWords {
        let words = try VaultJSON.decode(InviteWords.self, from: await vault.call("words"))
        #if DEBUG && targetEnvironment(simulator)
        // The tests can't look at the screen for somebody else.
        if let folder = PhoneMember.testFiles { try Data(words.link.utf8).write(to: folder.appendingPathComponent("invite.txt"), options: .atomic) }
        #endif
        return words
    }

    func invite(_ words: String, name: String, person: String) async throws -> NewAdministrator {
        try VaultJSON.decode(NewAdministrator.self, from: await vault.call("invite", name, with: ["words": words, "person": person], asking: "Invite \(name.plain)"))
    }

    func review(_ change: AdministratorChange) async throws -> ChangeReview {
        try VaultJSON.decode(ChangeReview.self, from: await vault.call("review", with: ["change": json(change)]))
    }

    func administer(_ change: AdministratorChange) async throws -> ChangeResult {
        try VaultJSON.decode(ChangeResult.self, from: await vault.call("administer", with: ["change": json(change)], asking: "Change who administers \(organization)"))
    }

    func waiting() async throws -> [WaitingChange] {
        try VaultJSON.decode([WaitingChange].self, from: await vault.call("drafts", asking: "See what waits for you"))
    }

    func sign(_ id: String) async throws -> ChangeResult {
        try VaultJSON.decode(ChangeResult.self, from: await vault.call("sign", id, asking: "Change who administers \(organization)"))
    }

    private func json(_ change: AdministratorChange) throws -> Any {
        try JSONSerialization.jsonObject(with: JSONEncoder().encode(change))
    }
}
