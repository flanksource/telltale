import Foundation

// What the screens can show once telltale has a source for it. Until then only
// the demo has any.

/// Service is what a request is for, and whose logo it has.
public enum Service: String, CaseIterable, Sendable {
    case kubernetes = "k8s", aws, googleCloud = "gcp", postgres, github, cloudflare, mcp, claude, openai, http

    public var name: String {
        switch self {
        case .kubernetes: return "Kubernetes"
        case .aws: return "AWS"
        case .googleCloud: return "Google Cloud"
        case .postgres: return "PostgreSQL"
        case .github: return "GitHub"
        case .cloudflare: return "Cloudflare"
        case .mcp: return "MCP server"
        case .claude: return "Claude API"
        case .openai: return "OpenAI API"
        case .http: return "HTTP API"
        }
    }

    /// The service that the policy's name for an operation has as a word.
    public init?(operation: String) {
        let words = operation.lowercased().split { !$0.isLetter && !$0.isNumber }.map(String.init)
        let named = ["kubernetes": Service.kubernetes, "postgresql": .postgres]
        guard let found = words.lazy.compactMap({ named[$0] ?? Service(rawValue: $0) }).first else { return nil }
        self = found
    }
}

/// HolderGroup is one of the groups that all have to agree.
public struct HolderGroup: Equatable, Identifiable, Sendable {
    public var name: String
    public var need: Int
    public var members: [String]
    public var agreed: [String]
    /// This device's member, if it is in the group.
    public var you: String?
    public var note: String

    public init(_ name: String, need: Int, members: [String], agreed: [String] = [], you: String? = nil, note: String = "") {
        (self.name, self.need, self.members, self.agreed, self.you, self.note) = (name, need, members, agreed, you, note)
    }

    public var id: String { name }
    public var isMet: Bool { agreed.count >= need }
}

/// RequestContext is what the policy says about a request.
public struct RequestContext: Equatable, Sendable {
    public var groups: [HolderGroup]
    public var permits: String?
    public var version: Int?
    public var asked: Date?
    public var settles: Date?

    public init(groups: [HolderGroup], permits: String? = nil, version: Int? = nil, asked: Date? = nil, settles: Date? = nil) {
        (self.groups, self.permits, self.version, self.asked, self.settles) = (groups, permits, version, asked, settles)
    }
}

public struct Evidence: Equatable, Sendable {
    public struct Observer: Equatable, Identifiable, Sendable {
        public var name: String
        public var independent: Bool
        public var at: Date
        public var id: String { name }
        public init(_ name: String, independent: Bool, at: Date) { (self.name, self.independent, self.at) = (name, independent, at) }
    }
    public struct Check: Equatable, Identifiable, Sendable {
        public var name: String
        public var detail: String
        public var passed: Bool
        public var id: String { name }
        public init(_ name: String, _ detail: String, passed: Bool) { (self.name, self.detail, self.passed) = (name, detail, passed) }
    }
    public var observers: [Observer]
    public var checks: [Check]

    public init(observers: [Observer], checks: [Check]) { (self.observers, self.checks) = (observers, checks) }
}

public struct PastRequest: Equatable, Identifiable, Sendable {
    public enum Decision: Equatable, Sendable { case you, together(String), automatic, refused, ended }
    public var id: String
    public var service: Service
    public var title: String
    public var detail: String
    public var decision: Decision
    /// The vault request that it was, to open it again.
    public var request: String?
    public var isRecent: Bool

    public init(_ id: String, _ service: Service, _ title: String, _ detail: String, _ decision: Decision, request: String? = nil, isRecent: Bool = false) {
        (self.id, self.service, self.title, self.detail, self.decision, self.request, self.isRecent) = (id, service, title, detail, decision, request, isRecent)
    }
}

public struct SecretShares: Equatable, Identifiable, Sendable {
    public var secret: String
    public var version: Int
    public var use: String
    public var groups: [HolderGroup]
    public var id: String { secret }

    public init(_ secret: String, version: Int, use: String, groups: [HolderGroup]) {
        (self.secret, self.version, self.use, self.groups) = (secret, version, use, groups)
    }
}

public struct Device: Equatable, Identifiable, Sendable {
    public enum Kind: Equatable, Sendable { case phone, mac }
    /// Organization/name.
    public var id: String
    public var kind: Kind
    public var isThis: Bool
    public var note: String

    public init(_ id: String, _ kind: Kind, isThis: Bool, note: String) {
        (self.id, self.kind, self.isThis, self.note) = (id, kind, isThis, note)
    }
}

public struct Enrolment: Equatable, Sendable {
    public var organization: String
    public var words: [String]
    public var signed: Int
    public var need: Int

    public init(organization: String, words: [String], signed: Int, need: Int) {
        (self.organization, self.words, self.signed, self.need) = (organization, words, signed, need)
    }
}

/// SignIn is one's own, which nobody else has to agree to.
public struct SignIn: Equatable, Identifiable, Sendable {
    public var id: String
    public var service: Service
    public var target: String
    public var permits: String
    public var device: String
    public var reason: String
    public var minutes: Int

    public init(id: String, service: Service, target: String, permits: String, device: String, reason: String, minutes: Int) {
        (self.id, self.service, self.target, self.permits) = (id, service, target, permits)
        (self.device, self.reason, self.minutes) = (device, reason, minutes)
    }
}

public struct SignInGrant: Equatable, Sendable {
    public var signIn: SignIn
    public var confirmed: Date
    public var issued: Date
    public var ends: Date

    public init(signIn: SignIn, confirmed: Date, issued: Date, ends: Date) {
        (self.signIn, self.confirmed, self.issued, self.ends) = (signIn, confirmed, issued, ends)
    }

    public func left(at now: Date) -> TimeInterval { max(0, ends.timeIntervalSince(now)) }
}
