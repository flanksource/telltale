import Foundation

/// Notifier shows notifications of requests.
@MainActor
public protocol Notifier: AnyObject {
    /// Asks whether it may, unless somebody answered that before.
    func ask() async
    /// Whether it was shown.
    func show(_ note: RequestNote) async -> Bool
    func withdraw(_ ids: [String])
}

/// VaultWatcher looks at a vault now and then, and never brings up a request for a finger.
/// It keeps which requests were told in a store, for when the app starts again.
@MainActor
public final class VaultWatcher: ObservableObject {
    @Published public private(set) var watch: Watch
    @Published public private(set) var isLooking = false

    private let vault: any QuietVault
    private let notifier: (any Notifier)?
    private let store: UserDefaults
    private let now: @Sendable () -> Date
    private var step: Task<Void, Never>?
    private var isStopped = false
    private var key: String { "told " + vault.source }

    public init(vault: any QuietVault, notifier: (any Notifier)?, store: UserDefaults, now: @escaping @Sendable () -> Date = { Date() }) {
        (self.vault, self.notifier, self.store, self.now) = (vault, notifier, store, now)
        watch = Watch(told: store.dictionary(forKey: "told " + vault.source) as? [String: Date] ?? [:])
    }

    /// Looks once, unless it does already, and from then on when it is time.
    public func look() async {
        guard !isLooking, !isStopped else { return }
        isLooking = true
        let glance = await vault.glance()
        isLooking = false
        await take(glance)
    }

    /// Takes what somebody read in the window, who may have used their finger for it.
    public func saw(_ overview: Loaded<Overview>) async {
        guard case .ready(let read) = overview else { return }
        // Somebody who has a vault and looks at it knows what the question is about.
        await notifier?.ask()
        await take(.read(read))
    }

    /// Reads with a finger. Only somebody who asks for it may start this.
    public func unlock() async {
        guard !isLooking, !isStopped else { return }
        isLooking = true
        let read = await Loaded.from(vault.overview)
        isLooking = false
        if case .failed(let problem) = read { await take(.failed(problem)) } else { await saw(read) }
    }

    public func stop() {
        isStopped = true
        step?.cancel()
    }

    private func take(_ glance: Glance) async {
        guard !isStopped else { return }
        let news = watch.take(glance, at: now())
        withdraw(news.over)
        for request in news.new {
            let shown = await notifier?.show(RequestNote(request)) ?? false
            watch.finish(request, shown: shown)
            if shown { keep() }
        }
        plan()
    }

    private func withdraw(_ ids: [String]) {
        guard !ids.isEmpty else { return }
        notifier?.withdraw(ids)
        keep()
    }

    private func keep() { store.set(watch.told, forKey: key) }

    private func plan() {
        step?.cancel()
        guard !isStopped, let next = watch.nextStep else { return }
        step = Task { [weak self, now] in
            try? await Task.sleep(for: .seconds(max(1, next.timeIntervalSince(now()))))
            guard !Task.isCancelled, let self else { return }
            // A look that begins here must outlive the next plan, which cancels this task.
            Task { await self.go() }
        }
    }

    private func go() async {
        withdraw(watch.expire(at: now()))
        if let next = watch.nextLook, next <= now() { await look() } else { plan() }
    }
}
