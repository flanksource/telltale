import Foundation

/// Unavailable is something that telltale has no source for yet.
public struct Unavailable: LocalizedError, Equatable, Sendable {
    public var why: String
    public init(_ why: String) { self.why = why }
    public var errorDescription: String? { why }
}

/// Receipt is what is known once a share was given.
public struct Receipt: Equatable, Sendable {
    public struct Step: Equatable, Sendable {
        public var label: String
        public var at: Date?
        public init(_ label: String, at: Date? = nil) { (self.label, self.at) = (label, at) }
    }
    public var title: String
    public var message: String
    public var steps: [Step]
    /// Every group has what it needs, as far as the client was told.
    public var complete: Bool

    public init(title: String, message: String, steps: [Step], complete: Bool) {
        (self.title, self.message, self.steps, self.complete) = (title, message, steps, complete)
    }
}

/// VaultClient is where the screens get everything from, and what they can do.
public protocol VaultClient: Sendable {
    /// Everything is made up.
    var isDemo: Bool { get }
    /// What it reads, such as the path of the identity.
    var source: String { get }
    /// How the device asks who is there, if that is known.
    var biometrics: String? { get }
    /// Who administers the vault, where a client can say that.
    var administration: (any AdministrationClient)? { get }

    func overview() async throws -> Overview
    func show(_ id: String) async throws -> CheckedRequest
    func approve(_ request: VaultRequest) async throws -> Receipt
    func refuse(_ id: String, reason: String) async throws
    func suspend(_ member: String, reason: String) async throws
    /// Gives the public halves, as text for the administrators.
    func makeKeys(in directory: String) async throws -> String

    func context(of request: VaultRequest) async throws -> RequestContext
    func evidence(for request: VaultRequest) async throws -> Evidence
    func history() async throws -> [PastRequest]
    func shares() async throws -> [SecretShares]
    func devices() async throws -> [Device]
    func enrolment() async throws -> Enrolment
    func signIn() async throws -> SignIn?
    func confirm(_ signIn: SignIn) async throws -> SignInGrant
    func end(_ grant: SignInGrant) async throws
}

/// A client that has no source for something says so. It never makes it up.
extension VaultClient {
    public var administration: (any AdministrationClient)? { nil }
    public func context(of request: VaultRequest) async throws -> RequestContext {
        throw Unavailable("telltale doesn’t say how many holders each group needs, or what the policy allows.")
    }
    public func evidence(for request: VaultRequest) async throws -> Evidence {
        throw Unavailable("telltale checks the evidence and reports the first problem. It doesn’t list the observers or each check.")
    }
    public func history() async throws -> [PastRequest] {
        throw Unavailable("telltale lists only open vault requests. It has no list of earlier ones, or of what its proxies let through.")
    }
    public func shares() async throws -> [SecretShares] {
        throw Unavailable("telltale doesn’t say which secrets this device holds a share of, or who holds the others.")
    }
    public func devices() async throws -> [Device] {
        throw Unavailable("telltale has no command that lists your devices.")
    }
    public func enrolment() async throws -> Enrolment {
        throw Unavailable("Apple’s attestation and the comparison of words are not built. Give the public keys to an administrator in person.")
    }
    public func signIn() async throws -> SignIn? {
        throw Unavailable("telltale can’t ask this app to confirm your own sign-ins yet.")
    }
    public func confirm(_ signIn: SignIn) async throws -> SignInGrant {
        throw Unavailable("telltale can’t ask this app to confirm your own sign-ins yet.")
    }
    public func end(_ grant: SignInGrant) async throws {
        throw Unavailable("telltale can’t end a sign-in from this app yet.")
    }
}
