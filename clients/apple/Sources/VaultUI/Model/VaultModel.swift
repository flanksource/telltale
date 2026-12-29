import Foundation

/// Loaded is something from a client, or why it is not there.
public enum Loaded<Value: Equatable & Sendable>: Equatable, Sendable {
    case loading
    case ready(Value)
    /// There is no source for it.
    case unavailable(String)
    case failed(String)

    public var value: Value? {
        if case .ready(let value) = self { return value }
        return nil
    }

    static func from(_ get: () async throws -> Value) async -> Loaded {
        do {
            return .ready(try await get())
        } catch let error as Unavailable {
            return .unavailable(error.why)
        } catch {
            return .failed(message(error))
        }
    }
}

/// The error in its own words. Nothing is made softer or left out.
func message(_ error: Error) -> String {
    (error as? LocalizedError)?.errorDescription ?? String(describing: error)
}

public enum Tab: Int, CaseIterable, Sendable {
    case requests, shares, devices
    var title: String { ["Requests", "Shares", "Devices"][rawValue] }
}

public enum Route: Equatable, Sendable {
    case request(String), evidence, signIn, signedIn, all, enrol, administrators
}

/// VaultModel is the app: where it is, and what it has read. It reads only when
/// somebody asks, since a key in the Secure Enclave can need a finger.
@MainActor
public final class VaultModel: ObservableObject {
    public let client: any VaultClient
    let now: @Sendable () -> Date
    /// Nothing for a client that has none.
    public let administrators: AdministratorsModel?
    /// Starts to join as an administrator, where the app can.
    let becomeAdministrator: (() -> Void)?
    /// Leaves a vault that can't be read any more, where the app can.
    let startOver: (() -> Void)?

    @Published public private(set) var overview: Loaded<Overview> = .loading
    @Published public private(set) var contexts: [String: RequestContext] = [:]
    @Published public private(set) var history: Loaded<[PastRequest]> = .loading
    @Published public private(set) var shares: Loaded<[SecretShares]> = .loading
    @Published public private(set) var devices: Loaded<[Device]> = .loading
    @Published public private(set) var enrolment: Loaded<Enrolment> = .loading
    @Published public private(set) var signIn: Loaded<SignIn?> = .loading
    @Published public private(set) var grant: SignInGrant?
    @Published public private(set) var signInProblem: String?
    @Published public private(set) var readAt: Date?
    @Published public private(set) var isReading = false
    @Published public var tab: Tab = .requests
    @Published public private(set) var path: [Route] = []
    @Published public private(set) var review: ReviewModel?

    public init(client: any VaultClient, now: @escaping @Sendable () -> Date = { Date() }, becomeAdministrator: (() -> Void)? = nil, startOver: (() -> Void)? = nil) {
        (self.client, self.now, self.becomeAdministrator, self.startOver) = (client, now, becomeAdministrator, startOver)
        administrators = client.administration.map(AdministratorsModel.init)
    }

    public func reload() async {
        guard !isReading else { return }
        isReading = true
        defer { isReading = false }
        overview = await .from(client.overview)
        readAt = overview.value == nil ? nil : now()
        contexts = [:]
        for request in overview.value?.open ?? [] {
            if case .ready(let context) = await Loaded.from({ try await client.context(of: request) }) {
                contexts[request.id] = context
            }
        }
        history = await .from(client.history)
        shares = await .from(client.shares)
        devices = await .from(client.devices)
        enrolment = await .from(client.enrolment)
        signIn = await .from(client.signIn)
        if overview.value != nil { await administrators?.reload() }
    }

    public func open(_ route: Route) {
        if case .request(let id) = route {
            review = ReviewModel(id: id, client: client, now: now)
        }
        path.append(route)
    }

    public func back() {
        guard let last = path.popLast() else { return }
        if case .request = last { review = nil }
    }

    public func home() {
        (path, review, tab) = ([], nil, .requests)
    }

    public func select(_ tab: Tab) {
        home()
        self.tab = tab
    }

    /// The canaries that keep a vault from acting.
    func trips(of vault: String) -> [Trip] {
        overview.value?.events.filter { $0.vault == vault } ?? []
    }

    public func confirmSignIn() async {
        guard let wanted = signIn.value ?? nil else { return }
        do {
            grant = try await client.confirm(wanted)
            signInProblem = nil
            path.append(.signedIn)
        } catch {
            signInProblem = message(error)
        }
    }

    public func endSignIn() async {
        guard let given = grant else { return }
        do {
            try await client.end(given)
            (grant, signInProblem) = (nil, nil)
            home()
            await reload()
        } catch {
            signInProblem = message(error)
        }
    }
}

/// ReviewModel is one request, from its check to the answer.
@MainActor
public final class ReviewModel: ObservableObject {
    public enum Action: Equatable, Sendable {
        case none, approving, refusing
        case approved(Receipt)
        case refused(reason: String)
        /// What was checked before may not hold any more.
        case failed(String)
    }

    public let id: String
    let client: any VaultClient
    let now: @Sendable () -> Date

    @Published public private(set) var checked: Loaded<CheckedRequest> = .loading
    @Published public private(set) var context: Loaded<RequestContext> = .loading
    @Published public private(set) var evidence: Loaded<Evidence> = .loading
    @Published public private(set) var checkedAt: Date?
    @Published public private(set) var action: Action = .none
    @Published public private(set) var isChecking = false

    public init(id: String, client: any VaultClient, now: @escaping @Sendable () -> Date = { Date() }) {
        (self.id, self.client, self.now) = (id, client, now)
    }

    public var isBusy: Bool { isChecking || action == .approving || action == .refusing }

    /// Whether the button works. It needs a check with no problem, and nothing
    /// that went wrong since.
    public var mayApprove: Bool {
        guard !isBusy, action == .none, let checked = checked.value else { return false }
        return checked.mayApprove(at: now())
    }

    public func check() async {
        guard !isBusy else { return }
        isChecking = true
        defer { isChecking = false }
        (checked, context, evidence, checkedAt) = (.loading, .loading, .loading, nil)
        checked = await .from { [client, id] in
            let shown = try await client.show(id)
            guard shown.request.id == id else {
                throw WrongRequest(asked: id, got: shown.request.id)
            }
            return shown
        }
        if case .failed = action { action = .none }
        guard let request = checked.value?.request else { return }
        checkedAt = now()
        context = await .from { [client] in try await client.context(of: request) }
        evidence = await .from { [client] in try await client.evidence(for: request) }
    }

    public func approve() async {
        guard mayApprove, let request = checked.value?.request else { return }
        action = .approving
        do {
            action = .approved(try await client.approve(request))
        } catch {
            action = .failed(message(error))
        }
    }

    public var mayRefuse: Bool {
        guard !isBusy, let checked = checked.value else { return false }
        switch action {
        case .approved, .refused: return false
        default: return !checked.request.done && now() < checked.request.expires
        }
    }

    public func refuse(reason: String) async {
        guard mayRefuse else { return }
        action = .refusing
        do {
            try await client.refuse(id, reason: reason)
            action = .refused(reason: reason)
        } catch {
            action = .failed(message(error))
        }
    }

    struct WrongRequest: LocalizedError {
        var asked, got: String
        var errorDescription: String? { "telltale was asked for request \(asked), and answered with \(got)" }
    }
}
