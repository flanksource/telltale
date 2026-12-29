import Foundation

/// Core calls pkg/vault/mobile, which makes every check. One call runs at a
/// time: they share the copies of the ledgers.
enum Core {
    private static let queue = DispatchQueue(label: "com.flanksource.telltale.vault.core", qos: .userInitiated)

    /// What Go gets to use while a call runs.
    private final class Uses: @unchecked Sendable {
        let faces: Faces?
        private let lock = NSLock()
        private var isStopped = false, isOver = false
        init(_ faces: Faces?) { self.faces = faces }

        var number: UInt { UInt(bitPattern: Unmanaged.passUnretained(self).toOpaque()) }

        /// Ends a call, also one that is only about to start.
        func stop() {
            lock.withLock { isStopped = true }
            DispatchQueue.global().async { [self] in
                while !lock.withLock({ isOver }), TelltaleCancel(number) == 0 { usleep(50_000) }
            }
        }

        func run(_ work: () throws -> Data) throws -> Data {
            defer { lock.withLock { isOver = true } }
            guard !lock.withLock({ isStopped }) else { throw CancellationError() }
            return try work()
        }

        func use(_ key: Int32, _ input: Data) throws -> Data {
            guard let faces else { throw Problem("This iPhone has no keys yet.") }
            return try faces.use(key, input)
        }
    }

    /// Gives the JSON of the value. It stops when its task is cancelled.
    static func call(_ request: [String: Any], keys: PhoneKeys? = nil, reason: String = "", oneFace: Bool = false) async throws -> Data {
        let text = String(decoding: try JSONSerialization.data(withJSONObject: request), as: UTF8.self)
        let uses = Uses(keys.map { Faces(keys: $0, reason: reason, one: oneFace) })
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { done in
                queue.async { done.resume(with: Result { try uses.run { try answer(text, uses) } }) }
            }
        } onCancel: { uses.stop() }
    }

    private static func answer(_ request: String, _ uses: Uses) throws -> Data {
        let copy = strdup(request)
        defer { free(copy) }
        let answer = withExtendedLifetime(uses) {
            TelltaleCall(copy, { app, key, input, size, out, capacity in
                guard let app = UnsafeRawPointer(bitPattern: app), let input, let out else { return 0 }
                let uses = Unmanaged<Uses>.fromOpaque(app).takeUnretainedValue()
                do {
                    let made = try uses.use(key, Data(bytes: input, count: Int(size)))
                    guard made.count <= Int(capacity) else { return 0 }
                    made.copyBytes(to: out, count: made.count)
                    return Int32(made.count)
                } catch {
                    let why = Data(error.localizedDescription.utf8.prefix(Int(capacity)))
                    why.copyBytes(to: out, count: why.count)
                    return -Int32(why.count)
                }
            }, uses.number)
        }
        guard let answer else { throw Problem("Telltale gave no answer.") }
        defer { TelltaleFree(answer) }
        let read = try JSONSerialization.jsonObject(with: Data(String(cString: answer).utf8)) as? [String: Any]
        if let error = read?["error"] as? String {
            // Go has only the text of it.
            throw uses.faces?.ended == true ? KeysEnded() : Problem(error)
        }
        return try JSONSerialization.data(withJSONObject: read?["value"] ?? NSNull(), options: .fragmentsAllowed)
    }
}
