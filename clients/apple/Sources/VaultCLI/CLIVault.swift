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

/// Flag is set on one thread, and read on another.
private final class Flag: @unchecked Sendable {
    private let lock = NSLock()
    private var value = false
    var isSet: Bool { lock.withLock { value } }
    func set() { lock.withLock { value = true } }
}

/// CLIVault is a vault through the telltale command, which checks everything,
/// signs and gives shares. One command runs at a time: they share the copies of
/// the ledgers, and each may ask for a finger.
public actor CLIVault: QuietVault {
    public nonisolated let isDemo = false
    public nonisolated let biometrics: String? = nil
    public nonisolated let source: String

    let telltale: URL
    let identity: URL
    private var last: Task<Void, Never>?
    private nonisolated let children = Children()
    /// The exit code of telltale where it would have asked for a finger.
    static let needsTouch: Int32 = 77
    private let longestGlance: TimeInterval
    /// Those that only read, so that they can end with the app.
    private static let reads: Set = ["log", "show"]

    public init(telltale: URL, identity: URL, longestGlance: TimeInterval = 60) {
        (self.telltale, self.identity, self.longestGlance) = (telltale, identity, longestGlance)
        source = identity.path
    }

    public func overview() async throws -> Overview {
        try await read(Overview.self, "log")
    }

    public func glance() async -> Glance {
        guard FileManager.default.fileExists(atPath: identity.path) else { return .noVault }
        do {
            return .read(try await read(Overview.self, "log", options: ["--no-touch"], within: longestGlance))
        } catch let failure as CommandFailure where failure.status == Self.needsTouch {
            return .locked
        } catch {
            return .failed(error.localizedDescription)
        }
    }

    /// Ends what runs, and starts nothing more.
    public nonisolated func stop() { children.stop() }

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
        let made = try await run("keys", ["--in=enclave"], [(directory as NSString).expandingTildeInPath])
        return String(decoding: made, as: UTF8.self)
    }

    private func read<T: Decodable>(_ type: T.Type, _ command: String, _ operands: [String] = [], options: [String] = [], within limit: TimeInterval? = nil) async throws -> T {
        let output = try await run(command, ["--json"] + options, operands, within: limit)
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
    private func run(_ command: String, _ options: [String], _ operands: [String], within limit: TimeInterval? = nil) async throws -> Data {
        let arguments = ["vault", command, "--identity=" + identity.path] + options + ["--"] + operands
        let previous = last
        let task = Task { [telltale, children] in
            await previous?.value
            return try await Self.launch(telltale, arguments, command: command, within: limit, children)
        }
        last = Task { _ = await task.result }
        return try await task.value
    }

    private static func launch(_ program: URL, _ arguments: [String], command: String, within limit: TimeInterval?, _ children: Children) async throws -> Data {
        let process = Process(), output = Pipe(), problems = Pipe()
        process.executableURL = program
        process.arguments = arguments
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = output
        process.standardError = problems
        let status: Int32, isLate = Flag()
        // Both are read while it runs, so that neither can fill up and stop it.
        async let printed = Task.detached { output.fileHandleForReading.readDataToEndOfFile() }.value
        async let said = Task.detached { problems.fileHandleForReading.readDataToEndOfFile() }.value
        do {
            status = try await withCheckedThrowingContinuation { (ended: CheckedContinuation<Int32, Error>) in
                process.terminationHandler = { ended.resume(returning: $0.terminationStatus) }
                do { try children.start(process, finishesAlone: !Self.reads.contains(command)) } catch {
                    process.terminationHandler = nil
                    ended.resume(throwing: error)
                    return
                }
                guard let limit else { return }
                DispatchQueue.global().asyncAfter(deadline: .now() + limit) { [weak process] in
                    guard let process, process.isRunning else { return }
                    isLate.set()
                    process.terminate()
                }
            }
        } catch {
            try? output.fileHandleForWriting.close()
            try? problems.fileHandleForWriting.close()
            _ = await (printed, said)
            throw CommandFailure(command: command, status: -1, output: "\(program.path) did not start: \(error.localizedDescription)")
        }
        children.ended(process)
        let (data, text) = await (printed, String(decoding: said, as: UTF8.self))
        if let limit, isLate.isSet {
            throw CommandFailure(command: command, status: -1, output: "telltale vault \(command) took longer than \(Int(limit)) seconds, so the app stopped it")
        }
        guard status == 0 else {
            throw CommandFailure(command: command, status: status, output: text.trimmingCharacters(in: .whitespacesAndNewlines))
        }
        return data
    }
}
