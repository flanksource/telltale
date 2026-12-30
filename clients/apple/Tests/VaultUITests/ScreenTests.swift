#if os(macOS)
import AppKit
import SwiftUI
import Testing
@testable import VaultCLI
@testable import VaultUI

/// Draws every screen as the app does. With VAULT_SHOTS it also keeps them there
/// as PNG files, to look at.
@MainActor
@Suite("Every screen draws", .serialized)
struct ScreenTests {
    struct Look: Sendable {
        var name: String
        var isDark = false
        var scale = 1.0
        var height: CGFloat = 844
    }

    nonisolated static let looks = [Look(name: "light"), Look(name: "dark", isDark: true), Look(name: "large", scale: 1.6, height: 1500)]

    func draw(_ model: VaultModel, _ name: String, _ look: Look) async throws {
        let view = NSHostingView(rootView: VaultRoot(model: model).environment(\.textScale, look.scale))
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 390, height: look.height), styleMask: [.borderless], backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.appearance = NSAppearance(named: look.isDark ? .darkAqua : .aqua)
        window.contentView = view
        for _ in 0..<40 where model.isReading || model.readAt == nil && !model.overview.isOver || model.review.map({ $0.isBusy || $0.checkedAt == nil && !$0.checked.isOver }) == true {
            try await Task.sleep(for: .milliseconds(50))
        }
        try await Task.sleep(for: .milliseconds(400))
        view.layoutSubtreeIfNeeded()
        let image = try #require(view.bitmapImageRepForCachingDisplay(in: view.bounds))
        view.cacheDisplay(in: view.bounds, to: image)
        #expect(image.pixelsWide >= 390)
        let needed = NSHostingController(rootView: VaultRoot(model: model).environment(\.textScale, look.scale)).sizeThatFits(in: CGSize(width: 390, height: look.height))
        #expect(needed.width <= 390, "\(name) is wider than the screen")
        #expect(view.bounds.height <= look.height, "\(name) can't be made as low as the screen")
        window.contentView = nil
        guard let folder = ProcessInfo.processInfo.environment["VAULT_SHOTS"] else { return }
        let png = try #require(image.representation(using: .png, properties: [:]))
        try png.write(to: URL(fileURLWithPath: folder).appendingPathComponent("\(name)-\(look.name).png"))
    }

    private func demo(_ go: (VaultModel) async -> Void = { _ in }) async -> VaultModel {
        let model = VaultModel(client: DemoVault())
        await model.reload()
        await go(model)
        return model
    }

    @Test("the design's twelve, with sample data", arguments: looks)
    func design(_ look: Look) async throws {
        try await draw(await demo(), "01-main", look)
        try await draw(await demo { $0.open(.request(DemoVault.token)) }, "02-review", look)
        try await draw(await demo { $0.open(.request(DemoVault.token)); await $0.review?.check(); $0.open(.evidence) }, "03-evidence", look)
        try await draw(await demo { $0.open(.request(DemoVault.token)); await $0.review?.check(); await $0.review?.approve() }, "04-approved", look)
        try await draw(await demo { $0.open(.request(DemoVault.release)) }, "05-settling", look)
        try await draw(await demo { $0.open(.request(DemoVault.canary)) }, "06-refused", look)
        try await draw(await demo { $0.select(.shares) }, "07-shares", look)
        try await draw(await demo { $0.select(.devices) }, "08-devices", look)
        try await draw(await demo { $0.open(.enrol) }, "09-enrol", look)
        try await draw(await demo { $0.open(.signIn) }, "10-signin", look)
        try await draw(await demo { $0.open(.signIn); await $0.confirmSignIn() }, "11-signedin", look)
        try await draw(await demo { $0.open(.all) }, "12-types", look)
        try await draw(await demo { $0.open(.administrators) }, "13-administrators", look)
        try await draw(await demo { $0.open(.administrators); await $0.administrators?.invite(name: "dan", person: "dan") }, "14-invite", look)
        try await draw(await demo { $0.open(.administrators); await $0.administrators?.review(.init(remove: "bob", reason: "Left the team")) }, "15-change", look)
        try await draw(await demo { $0.open(.administrators); await $0.administrators?.look() }, "16-waiting", look)
    }

    @Test("the menu, in every state", arguments: looks.dropLast())
    func menu(_ look: Look) async throws {
        let vault = DemoVault()
        func watch(_ glances: Glance...) -> Watch {
            var watch = Watch()
            glances.forEach { _ = watch.take($0, at: Date()) }
            return watch
        }
        let on = MenuSettings(opensAtLogin: true), off = MenuSettings(opensAtLogin: false)
        try draw(watch(await vault.glance()), on, "40-menu-waiting", look, isDemo: true)
        try draw(watch(.read(Overview(ledgers: []))), off, "41-menu-nothing", look)
        try draw(watch(.locked), off, "42-menu-locked", look)
        try draw(watch(.noVault), off, "43-menu-no-vault", look)
        try draw(watch(.failed("Error: https://ledger.example/v1/ledger: dial tcp: lookup ledger.example: no such host")), off, "44-menu-failed", look)
        var all = MenuSettings(opensAtLogin: false, loginProblem: "macOS does not allow it yet. Turn it on in System Settings › General › Login Items.")
        (all.hasNoNotifications, all.arePagesOpen, all.hasCode) = (true, true, true)
        try draw(watch(await vault.glance()), all, "45-menu-pages", look)
    }

    private func draw(_ watch: Watch, _ settings: MenuSettings, _ name: String, _ look: Look, isDemo: Bool = false) throws {
        let view = NSHostingView(rootView: MenuPanel(watch: watch, isLooking: false, isDemo: isDemo, settings: settings, actions: MenuActions { _ in }))
        view.appearance = NSAppearance(named: look.isDark ? .darkAqua : .aqua)
        view.frame.size = view.fittingSize
        #expect(view.frame.width == 340 && view.frame.height < 700, "\(name) is \(view.frame.size)")
        try keep(view, "\(name)-\(look.name)")
    }

    private func keep(_ view: NSView, _ name: String) throws {
        view.layoutSubtreeIfNeeded()
        let image = try #require(view.bitmapImageRepForCachingDisplay(in: view.bounds))
        view.cacheDisplay(in: view.bounds, to: image)
        guard let folder = ProcessInfo.processInfo.environment["VAULT_SHOTS"] else { return }
        let png = try #require(image.representation(using: .png, properties: [:]))
        try png.write(to: URL(fileURLWithPath: folder).appendingPathComponent("\(name).png"))
    }

    private func real(_ checked: CheckedRequest, _ go: (VaultModel) async -> Void) async -> VaultModel {
        var checked = checked
        checked.request.expires = Date().addingTimeInterval(3000)
        let model = VaultModel(client: FakeVault(checked))
        await model.reload()
        await go(model)
        return model
    }

    @Test("those of a real vault, which knows less", arguments: looks.dropLast())
    func honest(_ look: Look) async throws {
        try await draw(await real(sample()) { _ in }, "20-main", look)
        try await draw(await real(sample()) { $0.open(.request("r1")) }, "21-review", look)
        try await draw(await real(sample()) { $0.open(.request("r1")); await $0.review?.check(); $0.open(.evidence) }, "22-evidence", look)
        try await draw(await real(sample("nobody approves their own request")) { $0.open(.request("r1")) }, "23-blocked", look)
        try await draw(await real(sample()) { $0.select(.shares) }, "24-shares", look)
        try await draw(await real(sample()) { $0.select(.devices) }, "25-devices", look)
        try await draw(await real(sample()) { $0.open(.enrol) }, "26-enrol", look)
        try await draw(await real(sample()) { $0.open(.signIn) }, "27-signin", look)
        try await draw(await real(sample()) { $0.open(.all) }, "28-types", look)
        let broken = VaultModel(client: FakeVault(failing: "Error: open /Users/alice/.config/telltale/vault-identity.yaml: no such file or directory"))
        await broken.reload()
        try await draw(broken, "29-failed", look)
    }
}

private extension Loaded {
    var isOver: Bool { self != .loading }
}
#endif
