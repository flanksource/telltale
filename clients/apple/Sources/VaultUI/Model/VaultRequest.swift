import Foundation

/// JSONValue is what a request's input can have.
public enum JSONValue: Codable, Equatable, Sendable {
    case string(String), number(Double), bool(Bool), null
    case list([JSONValue]), object([String: JSONValue])

    public init(from decoder: Decoder) throws {
        let value = try decoder.singleValueContainer()
        if value.decodeNil() {
            self = .null
        } else if let bool = try? value.decode(Bool.self) {
            self = .bool(bool)
        } else if let number = try? value.decode(Double.self) {
            self = .number(number)
        } else if let string = try? value.decode(String.self) {
            self = .string(string)
        } else if let list = try? value.decode([JSONValue].self) {
            self = .list(list)
        } else {
            self = .object(try value.decode([String: JSONValue].self))
        }
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .string(let value): try container.encode(value)
        case .number(let value): try container.encode(value)
        case .bool(let value): try container.encode(value)
        case .null: try container.encodeNil()
        case .list(let value): try container.encode(value)
        case .object(let value): try container.encode(value)
        }
    }

    /// text is the value in full, for somebody who has to judge it.
    public var text: String {
        if case .string(let value) = self { return value }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
        guard let data = try? encoder.encode(self) else { return String(describing: self) }
        return String(decoding: data, as: UTF8.self)
    }
}

/// VaultRequest is what was signed, and who has answered it.
public struct VaultRequest: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var secret: String
    public var operation: String
    public var input: [String: JSONValue]
    public var reason: String
    public var by: String
    /// Organization/name of the vault that does it.
    public var executor: String
    public var expires: Date
    /// Holders who gave their share, by group.
    public var agreed: [String: [String]]
    /// Why others did not agree.
    public var refused: [String: String]
    /// The vault has finished, which it also has when it failed.
    public var done: Bool

    public init(id: String, secret: String, operation: String, input: [String: JSONValue] = [:], reason: String = "", by: String, executor: String,
                expires: Date, agreed: [String: [String]] = [:], refused: [String: String] = [:], done: Bool = false) {
        (self.id, self.secret, self.operation, self.input, self.reason) = (id, secret, operation, input, reason)
        (self.by, self.executor, self.expires, self.agreed, self.refused, self.done) = (by, executor, expires, agreed, refused, done)
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        secret = try c.decode(String.self, forKey: .secret)
        operation = try c.decode(String.self, forKey: .operation)
        by = try c.decode(String.self, forKey: .by)
        executor = try c.decode(String.self, forKey: .executor)
        expires = try c.decode(Date.self, forKey: .expires)
        done = try c.decode(Bool.self, forKey: .done)
        // telltale leaves these out when they are empty.
        input = try c.decodeIfPresent([String: JSONValue].self, forKey: .input) ?? [:]
        reason = try c.decodeIfPresent(String.self, forKey: .reason) ?? ""
        agreed = try c.decodeIfPresent([String: [String]].self, forKey: .agreed) ?? [:]
        refused = try c.decodeIfPresent([String: String].self, forKey: .refused) ?? [:]
    }
}

/// Phase is where a request stands for whoever looks at it here.
public enum Phase: Equatable, Sendable {
    case open
    case settling(until: Date)
    /// Time or an observation can change it.
    case waiting(String)
    case canary(String)
    case blocked(String)
    case refused(by: String, reason: String)
    case expired
    case done
}

/// CheckedRequest is one that `telltale vault show` checked as this device's
/// holder. Only it can be approved: a list of open requests has no checks.
public struct CheckedRequest: Decodable, Equatable, Sendable {
    public var request: VaultRequest
    /// Why it cannot be approved here now.
    public var problem: String?

    public init(request: VaultRequest, problem: String? = nil) {
        (self.request, self.problem) = (request, problem)
    }

    private enum Keys: String, CodingKey { case problem }

    public init(from decoder: Decoder) throws {
        request = try VaultRequest(from: decoder)
        problem = try decoder.container(keyedBy: Keys.self).decodeIfPresent(String.self, forKey: .problem)
    }

    public func mayApprove(at now: Date) -> Bool {
        problem == nil && now < request.expires && !request.done && request.refused[request.executor] == nil
    }

    public func phase(at now: Date) -> Phase {
        if request.done { return .done }
        if now >= request.expires { return .expired }
        // Others can make up for a holder, and nobody for the vault that acts.
        if let reason = request.refused[request.executor] { return .refused(by: request.executor, reason: reason) }
        guard let problem else { return .open }
        if let until = Self.settles(problem) { return .settling(until: until) }
        if problem.hasPrefix("not yet") { return .waiting(problem) }
        if problem.hasPrefix("a canary of ") { return .canary(problem) }
        return .blocked(problem)
    }

    static func settles(_ problem: String) -> Date? {
        let start = "not yet: the request settles at "
        guard problem.hasPrefix(start) else { return nil }
        return VaultJSON.date(String(problem.dropFirst(start.count)))
    }
}

/// LedgerHead is how far this device has checked a ledger.
public struct LedgerHead: Codable, Equatable, Sendable {
    public var origin: String
    public var size: Int
    public var root: String

    public init(origin: String, size: Int, root: String) {
        (self.origin, self.size, self.root) = (origin, size, root)
    }

    /// telltale-vault/environment/organization
    private var parts: [Substring] { origin.split(separator: "/") }
    public var organization: String { parts.count == 3 ? String(parts[2]) : origin }
    public var isProduction: Bool { parts.count == 3 && parts[1] == "production" }
}

/// Trip is a canary that somebody used.
public struct Trip: Codable, Hashable, Sendable {
    public var vault: String
    public var canary: String
    public var event: String
    public var who: String
    public var when: Date

    public init(vault: String, canary: String, event: String, who: String, when: Date) {
        (self.vault, self.canary, self.event, self.who, self.when) = (vault, canary, event, who, when)
    }
}

/// Overview is what `telltale vault log` says.
public struct Overview: Decodable, Equatable, Sendable {
    public var ledgers: [LedgerHead]
    public var secrets: [String: Int]
    /// Nobody checked these yet: `show` does.
    public var open: [VaultRequest]
    /// The IDs of those that lack the answer of who reads this.
    public var waiting: [String]
    public var trips: [String: Trip]
    public var ignored: [String]

    public init(ledgers: [LedgerHead], secrets: [String: Int] = [:], open: [VaultRequest] = [], waiting: [String] = [], trips: [String: Trip] = [:], ignored: [String] = []) {
        (self.ledgers, self.secrets, self.open, self.waiting, self.trips, self.ignored) = (ledgers, secrets, open, waiting, trips, ignored)
    }

    /// What happened, the latest first. Every observer reports the same event, so
    /// there can be several trips of one.
    public var events: [Trip] {
        let known = Dictionary(trips.values.map { ([$0.vault, $0.event], $0) }) { first, _ in first }
        return known.values.sorted { ($0.when, $0.event) > ($1.when, $1.event) }
    }

    private enum Keys: String, CodingKey { case ledgers, secrets, open, waiting, trips, ignored }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: Keys.self)
        ledgers = try c.decode([LedgerHead].self, forKey: .ledgers)
        secrets = try c.decodeIfPresent([String: Int].self, forKey: .secrets) ?? [:]
        open = try c.decodeIfPresent([VaultRequest].self, forKey: .open) ?? []
        waiting = try c.decode([String].self, forKey: .waiting)
        trips = try c.decodeIfPresent([String: Trip].self, forKey: .trips) ?? [:]
        ignored = try c.decodeIfPresent([String].self, forKey: .ignored) ?? []
    }
}

/// VaultJSON reads what telltale prints with --json.
public enum VaultJSON {
    public static func date(_ text: String) -> Date? {
        let formatter = ISO8601DateFormatter()
        if let date = formatter.date(from: text) { return date }
        formatter.formatOptions.insert(.withFractionalSeconds)
        return formatter.date(from: text)
    }

    public static func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { decoder in
            let text = try decoder.singleValueContainer().decode(String.self)
            guard let date = date(text) else {
                throw DecodingError.dataCorrupted(.init(codingPath: decoder.codingPath, debugDescription: "\"\(text)\" is not a time"))
            }
            return date
        }
        return try decoder.decode(type, from: data)
    }
}
