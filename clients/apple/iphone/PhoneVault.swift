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

    private func call(_ op: String, _ id: String = "", reason: String = "", asking: String = "Use your vault") async throws -> Data {
        do {
            return try await Core.call(["op": op, "identity": member.identity, "id": id, "reason": reason], keys: member.keys, reason: asking)
        } catch let error as KeysEnded {
            await ended()
            throw error
        }
    }
}
