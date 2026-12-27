import Foundation
import VaultUI

/// CommandFailure is telltale's own answer when something is wrong.
public struct CommandFailure: LocalizedError, Equatable, Sendable {
    public var command: String
    public var status: Int32
    public var output: String

    public var errorDescription: String? {
        output.isEmpty ? "telltale vault \(command) ended with status \(status), and said nothing" : output
    }
}

struct Unreadable: LocalizedError {
    var command: String
    var error: Error
    var output: String
    var errorDescription: String? { "telltale vault \(command) printed something else than expected: \(error)\n\(output)" }
}

/// CLIVault is a vault through the telltale command, which checks everything,
/// signs and gives shares. One command runs at a time: they share the copies of
/// the ledgers, and each may ask for a finger.
public actor CLIVault: VaultClient {
    public nonisolated let isDemo = false
    public nonisolated let biometrics: String? = nil
    public nonisolated let source: String

    let telltale: URL
    let identity: URL
    let helper: URL
    private var last: Task<Void, Never>?

    public init(telltale: URL, identity: URL, helper: URL) {
        (self.telltale, self.identity, self.helper) = (telltale, identity, helper)
        source = identity.path
    }

    public func overview() async throws -> Overview {
        try await read(Overview.self, "log")
    }

    public func show(_ id: String) async throws -> CheckedRequest {
        try await read(CheckedRequest.self, "show", [id])
    }

    public func approve(_ request: VaultRequest) async throws -> Receipt {
        _ = try await run("approve", [request.id])
        return Receipt(
            title: "Your share is given",
            message: "telltale checked the request again, recorded your approval and sent your share. The vault acts once every group agrees.",
            steps: [.init("Your approval recorded"), .init("Your share sent to \(request.executor.plain)")], complete: false)
    }

    public func refuse(_ id: String, reason: String) async throws {
        _ = try await run("refuse", ["--reason=" + reason], [id])
    }

    public func suspend(_ member: String, reason: String) async throws {
        _ = try await run("suspend", ["--reason=" + reason], [member])
    }

    public func makeKeys(in directory: String) async throws -> String {
        let made = try await run("keys", ["--enclave=" + helper.path], [(directory as NSString).expandingTildeInPath])
        return String(decoding: made, as: UTF8.self)
    }

    private func read<T: Decodable>(_ type: T.Type, _ command: String, _ operands: [String] = []) async throws -> T {
        let output = try await run(command, ["--json"], operands)
        do {
            return try VaultJSON.decode(type, from: output)
        } catch {
            throw Unreadable(command: command, error: error, output: String(decoding: output, as: UTF8.self))
        }
    }

    private func run(_ command: String, _ operands: [String]) async throws -> Data {
        try await run(command, [], operands)
    }

    /// Operands come after "--", so that none of them can be an option.
    private func run(_ command: String, _ options: [String], _ operands: [String]) async throws -> Data {
        let arguments = ["vault", command, "--identity=" + identity.path] + options + ["--"] + operands
        let previous = last
        let task = Task { [telltale] in
            await previous?.value
            return try await Self.launch(telltale, arguments, command: command)
        }
        last = Task { _ = await task.result }
        return try await task.value
    }

    private static func launch(_ program: URL, _ arguments: [String], command: String) async throws -> Data {
        let process = Process(), output = Pipe(), problems = Pipe()
        process.executableURL = program
        process.arguments = arguments
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = output
        process.standardError = problems
        let status: Int32
        // Both are read while it runs, so that neither can fill up and stop it.
        async let printed = Task.detached { output.fileHandleForReading.readDataToEndOfFile() }.value
        async let said = Task.detached { problems.fileHandleForReading.readDataToEndOfFile() }.value
        do {
            status = try await withCheckedThrowingContinuation { (ended: CheckedContinuation<Int32, Error>) in
                process.terminationHandler = { ended.resume(returning: $0.terminationStatus) }
                do { try process.run() } catch {
                    process.terminationHandler = nil
                    ended.resume(throwing: error)
                }
            }
        } catch {
            try? output.fileHandleForWriting.close()
            try? problems.fileHandleForWriting.close()
            _ = await (printed, said)
            throw CommandFailure(command: command, status: -1, output: "\(program.path) did not start: \(error.localizedDescription)")
        }
        let (data, text) = await (printed, String(decoding: said, as: UTF8.self))
        guard status == 0 else {
            throw CommandFailure(command: command, status: status, output: text.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        return data
    }
}
