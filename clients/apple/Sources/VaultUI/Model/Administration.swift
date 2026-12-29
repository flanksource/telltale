import Foundation

/// Administration is who signs for the organization, and what to say about that.
public struct Administration: Codable, Equatable, Sendable {
    public struct Admin: Codable, Equatable, Identifiable, Sendable {
        public var name, person: String
        /// It is this device's.
        public var me: Bool?
        public var id: String { name }
        public init(_ name: String, person: String, me: Bool = false) { (self.name, self.person, self.me) = (name, person, me) }
    }
    public var organization: String
    public var admins: [Admin]
    /// How many people have to sign a change.
    public var need: Int
    public var cautions: [String]?

    public init(organization: String, admins: [Admin], need: Int, cautions: [String]? = nil) {
        (self.organization, self.admins, self.need, self.cautions) = (organization, admins, need, cautions)
    }

    public var me: Admin? { admins.first { $0.me == true } }
    public var people: Int { Set(admins.map(\.person)).count }
}

/// InviteWords are said to the person who joins. The link is the same, for a QR code.
public struct InviteWords: Codable, Equatable, Sendable {
    public var words, link: String
    public init(words: String, link: String) { (self.words, self.link) = (words, link) }
}

/// NewAdministrator is who answered an invite, as they signed it.
public struct NewAdministrator: Codable, Equatable, Sendable {
    public var name, person: String
    public var key: Data
    public var accepts: Data?
    public init(name: String, person: String, key: Data, accepts: Data? = nil) { (self.name, self.person, self.key, self.accepts) = (name, person, key, accepts) }
}

/// AdministratorChange is one change of who administers.
public struct AdministratorChange: Codable, Equatable, Sendable {
    public var add: NewAdministrator?
    public var remove: String?
    /// How many people have to sign from then on, if that changes.
    public var need: Int?
    public var reason: String?
    public init(add: NewAdministrator? = nil, remove: String? = nil, need: Int? = nil, reason: String? = nil) {
        (self.add, self.remove, self.need, self.reason) = (add, remove, need, reason)
    }
}

/// ChangeReview is what a change would do, before anybody signs it.
public struct ChangeReview: Codable, Equatable, Sendable {
    public var changes: [String]?
    public var cautions: [String]?
    public init(changes: [String], cautions: [String]? = nil) { (self.changes, self.cautions) = (changes, cautions) }
}

/// ChangeResult is what came of a signature. Waits is why it doesn't count yet.
public struct ChangeResult: Codable, Equatable, Sendable {
    public var id: String
    public var waits: String?
    public var cautions: [String]?
    public init(id: String, waits: String? = nil, cautions: [String]? = nil) { (self.id, self.waits, self.cautions) = (id, waits, cautions) }
}

/// WaitingChange is somebody else's, which needs another signature.
public struct WaitingChange: Codable, Equatable, Identifiable, Sendable {
    public var id, kind: String
    public var about, reason, waits: String?
    public var changes, cautions: [String]?
    /// Whose signatures were checked.
    public var signed: [String]?
    public var canSign: Bool
    public init(id: String, kind: String, about: String? = nil, reason: String? = nil, changes: [String]? = nil, cautions: [String]? = nil, signed: [String] = [], waits: String? = nil, canSign: Bool) {
        (self.id, self.kind, self.about, self.reason, self.changes, self.cautions, self.signed, self.waits, self.canSign) = (id, kind, about, reason, changes, cautions, signed, waits, canSign)
    }
}

/// AdministrationClient is where the screen of administrators gets everything from.
public protocol AdministrationClient: Sendable {
    func administrators() async throws -> Administration
    func words() async throws -> InviteWords
    /// Waits until somebody joined with the words, or its task is cancelled. It signs
    /// nothing about them.
    func invite(_ words: String, name: String, person: String) async throws -> NewAdministrator
    func review(_ change: AdministratorChange) async throws -> ChangeReview
    func administer(_ change: AdministratorChange) async throws -> ChangeResult
    func waiting() async throws -> [WaitingChange]
    func sign(_ id: String) async throws -> ChangeResult
}

/// AdministratorsModel goes from an idea of a change to a signature. Each signature is
/// for a change that the person has seen.
@MainActor
public final class AdministratorsModel: ObservableObject {
    public enum Step: Equatable, Sendable {
        case list
        case working(String)
        case inviting(InviteWords, name: String)
        /// Only the person can say whether the right one joined.
        case joined(NewAdministrator)
        case review(AdministratorChange, ChangeReview)
        case waiting([WaitingChange])
        case done(ChangeResult)
    }

    let client: any AdministrationClient
    @Published public private(set) var administration: Loaded<Administration> = .loading
    @Published public private(set) var step: Step = .list
    @Published public private(set) var problem: String?
    private var inviting: Task<Void, Never>?

    public init(client: any AdministrationClient) { self.client = client }

    /// A read that was stopped leaves what is known.
    public func reload() async {
        let now = await Loaded.from(client.administrators)
        if !Task.isCancelled { administration = now }
    }

    public func close() {
        inviting?.cancel()
        inviting = nil
        (step, problem) = (.list, nil)
    }

    /// Shows the words, and waits for somebody to use them until close.
    public func invite(name: String, person: String) async {
        if case .working = step { return }
        close()
        await run("Making three words") {
            let words = try await self.client.words()
            self.inviting?.cancel()
            self.step = .inviting(words, name: name)
            self.inviting = Task { [client = self.client] in
                do {
                    let newcomer = try await client.invite(words.words, name: name, person: person)
                    if !Task.isCancelled { self.step = .joined(newcomer) }
                } catch {
                    if !Task.isCancelled { (self.step, self.problem) = (.list, message(error)) }
                }
            }
        }
    }

    public func review(_ change: AdministratorChange) async {
        await run("Checking the change") { self.step = .review(change, try await self.client.review(change)) }
    }

    /// Signs the change that is shown, and no other.
    public func sign() async {
        guard case .review(let change, _) = step else { return }
        await run("Signing") { self.step = .done(try await self.client.administer(change)) }
        await reload()
    }

    public func look() async {
        await run("Reading what waits") { self.step = .waiting(try await self.client.waiting()) }
    }

    public func sign(_ change: WaitingChange) async {
        guard change.canSign, case .waiting(let shown) = step, shown.contains(change) else { return }
        await run("Signing") { self.step = .done(try await self.client.sign(change.id)) }
        await reload()
    }

    private func run(_ what: String, _ work: @escaping () async throws -> Void) async {
        let before = step
        (step, problem) = (.working(what), nil)
        do { try await work() } catch { (step, problem) = (before, message(error)) }
    }
}
