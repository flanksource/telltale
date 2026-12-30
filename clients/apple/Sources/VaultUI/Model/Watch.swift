import Foundation

/// Glance is what a look at the vault found that asked nobody for anything.
public enum Glance: Equatable, Sendable {
    case read(Overview)
    /// Nobody set up a vault here.
    case noVault
    /// Reading needs a finger again.
    case locked
    case failed(String)
}

/// QuietVault can be read while somebody does something else.
public protocol QuietVault: VaultClient {
    func glance() async -> Glance
}

/// Watch is what is known of the requests that wait for this person, when to look again,
/// and which of them were told.
public struct Watch: Equatable, Sendable {
    public enum State: Equatable, Sendable {
        case starting, noVault, locked
        case failed(String)
        /// The next to close is first.
        case read([VaultRequest])
    }

    /// News is what notifications have to change.
    public struct News: Equatable, Sendable {
        public var new: [VaultRequest] = []
        /// IDs of those that no longer wait.
        public var over: [String] = []
    }

    public static let interval: TimeInterval = 120
    public static let longest: TimeInterval = 900

    public private(set) var state = State.starting
    public private(set) var lookedAt: Date?
    /// Nothing while somebody has to unlock it first.
    public private(set) var nextLook: Date?
    /// Those that a notification was shown of, and when they close.
    public private(set) var told: [String: Date]
    private var telling: Set<String> = []
    private var failures = 0

    public init(told: [String: Date] = [:]) { self.told = told }

    public mutating func take(_ glance: Glance, at now: Date) -> News {
        lookedAt = now
        failures = if case .failed = glance { failures + 1 } else { 0 }
        switch glance {
        case .read(let overview):
            let waiting = overview.open.filter { overview.waiting.contains($0.id) && now < $0.expires }.sorted { ($0.expires, $0.id) < ($1.expires, $1.id) }
            state = .read(waiting)
            nextLook = now.addingTimeInterval(Self.interval)
            let new = waiting.filter { told[$0.id] == nil && !telling.contains($0.id) }
            telling.formUnion(new.map(\.id))
            return News(new: new, over: forget { id, _ in !waiting.contains { $0.id == id } })
        case .noVault:
            state = .noVault
            nextLook = now.addingTimeInterval(Self.interval)
        case .locked:
            state = .locked
            nextLook = nil
        case .failed(let problem):
            state = .failed(problem)
            nextLook = now.addingTimeInterval(min(Self.longest, Self.interval * pow(2, Double(min(failures, 10) - 1))))
        }
        // What it knew before may still wait, unless its time is over.
        return News(over: expire(at: now))
    }

    /// Records what became of a notification. One that was not shown is new the next time.
    public mutating func finish(_ request: VaultRequest, shown: Bool) {
        telling.remove(request.id)
        if shown { told[request.id] = request.expires }
    }

    /// Forgets those that closed by now, and gives the IDs of those that were told.
    public mutating func expire(at now: Date) -> [String] {
        if let waiting = waiting(at: now) { state = .read(waiting) }
        return forget { $1 <= now }
    }

    /// When there is something to do: to look again, or to forget what closes.
    public var nextStep: Date? {
        var known: [VaultRequest] = []
        if case .read(let requests) = state { known = requests }
        return (told.values + known.map(\.expires) + [nextLook].compactMap { $0 }).min()
    }

    /// Nothing if it isn't known, which is not the same as none.
    public func waiting(at now: Date) -> [VaultRequest]? {
        guard case .read(let requests) = state else { return nil }
        return requests.filter { now < $0.expires }
    }

    private mutating func forget(_ isOver: (String, Date) -> Bool) -> [String] {
        let over = told.filter { isOver($0.key, $0.value) }.keys.sorted()
        over.forEach { told[$0] = nil }
        return over
    }
}

extension String {
    /// Text that somebody else wrote, plain and on one line of at most that many characters.
    func short(_ longest: Int) -> String {
        let text = plain
        return text.count <= longest ? text : text.prefix(longest - 1) + "…"
    }
}

/// MenuText is what the menu bar says of a watch.
public struct MenuText: Equatable, Sendable {
    /// Beside the symbol in the menu bar.
    public var badge: String
    public var symbol: String
    public var title: String
    public var detail: String?

    public init(_ watch: Watch, at now: Date) {
        (badge, symbol, detail) = ("?", "lock.trianglebadge.exclamationmark", nil)
        switch watch.state {
        case .starting:
            (badge, symbol, title) = ("", "lock.shield", "Looking for requests")
        case .noVault:
            (badge, symbol, title) = ("", "lock.slash", "No vault is set up on this Mac")
            detail = "Join one, or create one, with telltale vault in a terminal."
        case .locked:
            title = "Unlock to see what waits"
            detail = "Reading your vault needs Touch ID once an hour. Until then nobody looks, and new requests aren’t shown."
        case .failed(let problem):
            title = "telltale couldn’t read your vault"
            detail = problem.short(300)
        case .read:
            let count = watch.waiting(at: now)?.count ?? 0
            (badge, symbol) = (count == 0 ? "" : "\(count)", count == 0 ? "lock.shield" : "lock.shield.fill")
            title = count == 0 ? "No request waits for you" : count == 1 ? "1 request waits for you" : "\(count) requests wait for you"
        }
    }
}

/// MenuRow is a request in the menu: what, who and why.
public struct MenuRow: Equatable, Identifiable, Sendable {
    public var id, title, by, why: String
    public var closes: Date

    public init(_ request: VaultRequest) {
        (id, closes) = (request.id, request.expires)
        title = request.title.short(80)
        by = "Asked by \(request.by.spaced.short(60))"
        why = request.reason.isEmpty ? "No reason was given" : request.reason.short(120)
    }
}

/// RequestNote is a notification of a request. A locked screen can show it to anybody, so it
/// has who and what, and not the reason, which can say anything.
public struct RequestNote: Equatable, Sendable {
    public static let hidden = "A request waits for you"
    public var id, title, body: String

    public init(_ request: VaultRequest) {
        id = request.id
        title = Self.hidden
        body = "\(request.by.spaced.short(60)) asks: \(request.title.short(80))"
    }
}
