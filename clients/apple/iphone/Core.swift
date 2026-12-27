import Foundation

/// Core calls pkg/vault/mobile, which makes every check. One call runs at a
/// time: they share the copies of the ledgers.
enum Core {
    private static let queue = DispatchQueue(label: "com.flanksource.telltale.vault.core", qos: .userInitiated)

    /// What Go gets to use while a call runs.
    private final class Uses {
        let keys: PhoneKeys?
        let reason: String
        init(keys: PhoneKeys?, reason: String) { (self.keys, self.reason) = (keys, reason) }

        func use(_ key: Int32, _ input: Data) throws -> Data {
            guard let keys else { throw Problem("This iPhone has no keys yet.") }
            return key == 0 ? try keys.signature(of: input) : try keys.secret(with: input, reason: reason)
        }
    }

    /// Gives the JSON of the value.
    static func call(_ request: [String: Any], keys: PhoneKeys? = nil, reason: String = "") async throws -> Data {
        let text = String(decoding: try JSONSerialization.data(withJSONObject: request), as: UTF8.self)
        return try await withCheckedThrowingContinuation { done in
            queue.async { done.resume(with: Result { try answer(text, Uses(keys: keys, reason: reason)) }) }
        }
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
            }, UInt(bitPattern: Unmanaged.passUnretained(uses).toOpaque()))
        }
        guard let answer else { throw Problem("Telltale gave no answer.") }
        defer { TelltaleFree(answer) }
        let read = try JSONSerialization.jsonObject(with: Data(String(cString: answer).utf8)) as? [String: Any]
        if let error = read?["error"] as? String { throw Problem(error) }
        return try JSONSerialization.data(withJSONObject: read?["value"] ?? NSNull(), options: .fragmentsAllowed)
    }
}
