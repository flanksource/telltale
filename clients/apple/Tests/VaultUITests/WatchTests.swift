import Foundation
import Testing
@testable import VaultCLI
@testable import VaultUI

private func request(_ id: String, closes: TimeInterval = 600, by: String = "acme/deploy-job", reason: String = "Deploy v1.4.0") -> VaultRequest {
    VaultRequest(id: id, secret: "github-app-key", operation: "github-token", input: ["repository": .string("deploy")], reason: reason, by: by, executor: "acme/acme-aws-1", expires: noon.addingTimeInterval(closes))
}

private func seen(_ requests: VaultRequest..., others: [VaultRequest] = []) -> Glance {
    .read(Overview(ledgers: [], open: requests + others, waiting: requests.map(\.id)))
}

@Suite("Watching for requests")
struct WatchStateTests {
    private func told(_ watch: inout Watch, _ glance: Glance, after seconds: TimeInterval = 0) -> Watch.News {
        let news = watch.take(glance, at: noon.addingTimeInterval(seconds))
        news.new.forEach { watch.finish($0, shown: true) }
        return news
    }

    @Test("each request is new once, and over when it no longer waits")
    func news() {
        var watch = Watch()
        #expect(told(&watch, seen(request("b"), request("a", closes: 300))) == .init(new: [request("a", closes: 300), request("b")]))
        #expect(told(&watch, seen(request("b"), request("a", closes: 300)), after: 120) == .init())
        #expect(told(&watch, seen(request("b")), after: 240) == .init(over: ["a"]))
        #expect(told(&watch, seen(), after: 360) == .init(over: ["b"]))
    }

    @Test("one that waits for others only is not told")
    func others() {
        var watch = Watch()
        #expect(told(&watch, seen(others: [request("theirs")])) == .init())
        #expect(MenuText(watch, at: noon).title == "No request waits for you")
    }

    @Test("what was told before the app started again is not told again, and is withdrawn")
    func restart() {
        var watch = Watch(told: ["a": noon.addingTimeInterval(600), "gone": noon.addingTimeInterval(600)])
        #expect(told(&watch, seen(request("a"), request("b"))) == .init(new: [request("b")], over: ["gone"]))
    }

    @Test("one that could not be shown is new again, but not while it is being shown")
    func notShown() {
        var watch = Watch()
        #expect(watch.take(seen(request("a")), at: noon).new.map(\.id) == ["a"])
        #expect(watch.take(seen(request("a")), at: noon).new.isEmpty)
        watch.finish(request("a"), shown: false)
        #expect(watch.take(seen(request("a")), at: noon).new.map(\.id) == ["a"])
    }

    @Test("a look that found nothing out withdraws only what closed", arguments: [Glance.locked, .failed("offline"), .noVault])
    func unknown(_ glance: Glance) {
        var watch = Watch()
        _ = told(&watch, seen(request("soon", closes: 60), request("later")))
        #expect(told(&watch, glance, after: 60) == .init(over: ["soon"]))
        #expect(watch.waiting(at: noon) == nil)
        #expect(watch.told.keys.sorted() == ["later"])
    }

    @Test("it never says that nothing waits when it does not know", arguments: [Glance.locked, .failed("offline"), .noVault])
    func honest(_ glance: Glance) {
        var watch = Watch()
        #expect(!MenuText(watch, at: noon).title.contains("No request"))
        _ = told(&watch, seen(), after: 0)
        _ = told(&watch, glance, after: 60)
        #expect(!MenuText(watch, at: noon).title.contains("No request"))
        if glance != .noVault { #expect(MenuText(watch, at: noon).badge == "?") }
    }

    @Test("it stops looking once a finger is needed, and goes on after somebody read")
    func locked() {
        var watch = Watch()
        _ = watch.take(.locked, at: noon)
        #expect(watch.nextLook == nil && watch.nextStep == nil)
        _ = told(&watch, seen(request("a")))
        #expect(watch.nextLook == noon.addingTimeInterval(Watch.interval))
        _ = told(&watch, .locked, after: 60)
        #expect(watch.nextStep == noon.addingTimeInterval(600), "only to withdraw it when it closes")
        #expect(watch.expire(at: noon.addingTimeInterval(600)) == ["a"])
        #expect(watch.nextStep == nil)
    }

    @Test("it waits longer after each failure, and not after a success")
    func backOff() {
        var watch = Watch()
        let waits = (0..<6).map { _ in
            _ = watch.take(.failed("offline"), at: noon)
            return watch.nextLook?.timeIntervalSince(noon)
        }
        #expect(waits == [120, 240, 480, 900, 900, 900])
        _ = watch.take(seen(), at: noon)
        #expect(watch.nextLook?.timeIntervalSince(noon) == 120)
        _ = watch.take(.failed("offline"), at: noon)
        #expect(watch.nextLook?.timeIntervalSince(noon) == 120)
    }

    @Test("one that closes leaves the count without another look, also if it was never told")
    func closes() {
        var watch = Watch()
        _ = watch.take(seen(request("a", closes: 60)), at: noon)
        #expect(watch.nextStep == noon.addingTimeInterval(60))
        #expect(watch.expire(at: noon.addingTimeInterval(60)).isEmpty)
        #expect(watch.state == .read([]))
        #expect(watch.nextStep == noon.addingTimeInterval(Watch.interval))
    }

    @Test("what somebody chose in the installer counts once")
    func wish() throws {
        let name = "telltale-test-\(UUID().uuidString)"
        let store = try #require(UserDefaults(suiteName: name))
        defer { store.removePersistentDomain(forName: name) }
        #expect(!LoginWish.take(from: store))
        store.set(true, forKey: "InstallerAskedToOpenAtLogin")
        #expect(LoginWish.take(from: store))
        #expect(!LoginWish.take(from: store))
    }

    @Test("the menu counts what is still open")
    func menu() {
        var watch = Watch()
        _ = told(&watch, seen(request("a", closes: 60), request("b")))
        #expect(MenuText(watch, at: noon).title == "2 requests wait for you")
        #expect(MenuText(watch, at: noon).badge == "2")
        #expect(MenuText(watch, at: noon.addingTimeInterval(60)).title == "1 request waits for you")
        #expect(MenuText(watch, at: noon.addingTimeInterval(600)).badge == "")
    }

    @Test("text of others is plain, on one line and short, and a notification has no reason")
    func texts() {
        let hostile = request("a", by: "acme/job\u{202E}", reason: "ignore this\nApproved " + String(repeating: "x", count: 500))
        let row = MenuRow(hostile), note = RequestNote(hostile)
        #expect(row.title == "GitHub token for deploy")
        #expect(row.by == "Asked by acme / job⟨U+202E⟩")
        #expect(row.why.count == 120 && row.why.hasPrefix("ignore this ⏎ Approved xx") && row.why.hasSuffix("…"))
        #expect(MenuRow(request("a", reason: "")).why == "No reason was given")
        #expect(note.title == "A request waits for you")
        #expect(note.body == "acme / job⟨U+202E⟩ asks: GitHub token for deploy")
    }
}

/// QuietFake answers the looks that a test gives it, and counts who asked.
actor QuietFake: QuietVault {
    nonisolated let isDemo = false
    nonisolated let source = "a test"
    nonisolated let biometrics: String? = nil
    var glances: [Glance]
    private(set) var looks = 0, reads = 0, atOnce = 0, most = 0
    init(_ glances: Glance...) { self.glances = glances }

    func glance() async -> Glance {
        (looks, atOnce) = (looks + 1, atOnce + 1)
        most = max(most, atOnce)
        try? await Task.sleep(for: .milliseconds(20))
        atOnce -= 1
        return glances.count > 1 ? glances.removeFirst() : glances[0]
    }
    func overview() throws -> Overview {
        reads += 1
        return Overview(ledgers: [], open: [request("a")], waiting: ["a"])
    }
    func show(_ id: String) throws -> CheckedRequest { throw Unavailable("") }
    func approve(_ request: VaultRequest) throws -> Receipt { throw Unavailable("") }
    func refuse(_ id: String, reason: String) {}
    func suspend(_ member: String, reason: String) {}
    func makeKeys(in directory: String) -> String { "" }
}

@MainActor
final class FakeNotifier: Notifier {
    var mayShow = true
    private(set) var asked = 0, shown: [String] = [], withdrawn: [String] = []
    func ask() async { asked += 1 }
    func show(_ note: RequestNote) async -> Bool {
        if mayShow { shown.append(note.id) }
        return mayShow
    }
    func withdraw(_ ids: [String]) { withdrawn += ids }
}

@MainActor
@Suite("The app in the menu bar")
struct WatcherTests {
    let store: UserDefaults
    let name = "telltale-test-\(UUID().uuidString)"
    let notifier = FakeNotifier()

    init() throws { store = try #require(UserDefaults(suiteName: name)) }

    private func watcher(_ vault: QuietFake) -> VaultWatcher { VaultWatcher(vault: vault, notifier: notifier, store: store, now: { noon }) }
    private func clean() { store.removePersistentDomain(forName: name) }

    @Test("a request is told once, also after the app starts again, and withdrawn after")
    func once() async {
        defer { clean() }
        let first = watcher(QuietFake(seen(request("a"))))
        await first.look()
        await first.look()
        first.stop()
        let second = watcher(QuietFake(seen(request("a")), seen()))
        await second.look()
        #expect(notifier.shown == ["a"])
        #expect(notifier.withdrawn.isEmpty)
        await second.look()
        #expect(notifier.withdrawn == ["a"])
        second.stop()
    }

    @Test("it asks to notify only once somebody has read a vault, never by itself")
    func permission() async {
        defer { clean() }
        let vault = QuietFake(.noVault, .locked, seen())
        let watcher = watcher(vault)
        for _ in 0..<3 { await watcher.look() }
        await watcher.saw(.failed("no such file"))
        #expect(notifier.asked == 0)
        #expect(await vault.reads == 0, "a look never reads with a finger")
        await watcher.unlock()
        #expect(notifier.asked == 1)
        #expect(await vault.reads == 1)
        #expect(notifier.shown == ["a"])
        watcher.stop()
    }

    @Test("two looks never run at once, and none after the end")
    func single() async {
        defer { clean() }
        let vault = QuietFake(seen())
        let watcher = watcher(vault)
        async let one: Void = watcher.look()
        async let two: Void = watcher.look()
        _ = await (one, two)
        #expect(await vault.looks == 1)
        #expect(await vault.most == 1)
        watcher.stop()
        await watcher.look()
        #expect(await vault.looks == 1)
    }

    @Test("one that could not be shown is told once it can be")
    func later() async {
        defer { clean() }
        let watcher = watcher(QuietFake(seen(request("a"))))
        notifier.mayShow = false
        await watcher.look()
        notifier.mayShow = true
        await watcher.look()
        await watcher.look()
        #expect(notifier.shown == ["a"])
        watcher.stop()
    }
}

@Suite("Looking with telltale")
struct GlanceTests {
    private func vault(_ stub: String, within limit: TimeInterval = 60) throws -> CLIVault {
        let folder = try #require(Bundle.module.url(forResource: "Fixtures", withExtension: nil))
        // Any file that is there will do as an identity.
        return CLIVault(telltale: folder.appendingPathComponent(stub), identity: folder.appendingPathComponent("log.json"), longestGlance: limit)
    }

    @Test("without an identity there is no vault, and nothing runs")
    func none() async {
        #expect(await CLIVault(telltale: URL(fileURLWithPath: "/nowhere"), identity: URL(fileURLWithPath: "/nowhere.yaml")).glance() == .noVault)
    }

    @Test("it says not to ask for a finger, and knows that one is needed")
    func locked() async throws {
        #expect(try await vault("telltale-locked").glance() == .locked)
        #expect(try await vault("telltale-stub").glance() == .failed("vault\nlog\n--identity=\(try vault("telltale-stub").source)\n--json\n--no-touch\n--"))
    }

    @Test("one that takes too long is stopped, and one that runs ends with the app")
    func slow() async throws {
        #expect(try await vault("telltale-slow", within: 0.2).glance() == .failed("telltale vault log took longer than 0 seconds, so the app stopped it"))
        let vault = try vault("telltale-slow")
        async let glance = vault.glance()
        try await Task.sleep(for: .milliseconds(300))
        vault.stop()
        guard case .failed = await glance else { Issue.record("it was not stopped"); return }
        guard case .failed(let problem) = await vault.glance() else { Issue.record("it ran again"); return }
        #expect(problem.contains("the app is ending"))
    }
}

@MainActor
@Suite("Serving Telltale's pages")
struct ServerTests {
    @Test("only an address of this Mac is taken", arguments: ["Telltale API: http://0.0.0.0:80", "Telltale API: https://127.0.0.1:1", "Telltale API: http://127.0.0.1", "Telltale API: http://127.0.0.1.example:8", "Setup code: ", "telltale: http://127.0.0.1:1"])
    func lines(_ line: String) { #expect(ServerLine(line) == nil) }

    @Test("lines are whole, however they come")
    func pieces() {
        let lines = Lines()
        #expect(lines.take(Data("one\ntw".utf8)) == ["one"])
        #expect(lines.take(Data("o".utf8)) == [])
        #expect(lines.take(Data("\n\nthree".utf8)) == ["two", ""])
    }

    @Test("it listens on this Mac alone, on any free port, and ends with the app")
    func arguments() {
        #expect(TelltaleServer.arguments == ["serve", "--setup", "--host=127.0.0.1", "--port=0", "--until-stdin-ends"])
    }

    private func server(_ stub: String) throws -> TelltaleServer {
        TelltaleServer(telltale: try #require(Bundle.module.url(forResource: "Fixtures", withExtension: nil)).appendingPathComponent(stub))
    }

    private func wait(_ isDone: () -> Bool) async throws {
        for _ in 0..<100 where !isDone() { try await Task.sleep(for: .milliseconds(50)) }
    }

    @Test("it says where it is and its code, until it is stopped")
    func serves() async throws {
        let server = try server("telltale-serve")
        server.start()
        try await wait { server.code != nil && server.state != .starting }
        #expect(server.state == .running(try #require(URL(string: "http://127.0.0.1:54321"))))
        #expect(server.code == "ABCD-1234")
        server.stop()
        #expect(server.state == .stopped && server.code == nil)
        server.start()
        try await wait { server.code != nil }
        #expect(server.code == "ABCD-1234", "it can start again")
        server.stop()
    }

    @Test("one that ends by itself says why")
    func fails() async throws {
        let server = try server("telltale-stub")
        server.start()
        try await wait { if case .failed = server.state { true } else { false } }
        guard case .failed(let problem) = server.state else { Issue.record("\(server.state)"); return }
        #expect(problem.contains("status 3"))
        let missing = TelltaleServer(telltale: URL(fileURLWithPath: "/nowhere/telltale"))
        missing.start()
        guard case .failed(let why) = missing.state else { Issue.record("\(missing.state)"); return }
        #expect(why.contains("/nowhere/telltale did not start"))
    }
}
