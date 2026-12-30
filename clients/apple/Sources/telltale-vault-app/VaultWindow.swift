import AppKit
import SwiftUI
import VaultUI

/// VaultWindow is the app's one window. SwiftUI's own would open whenever the app starts,
/// also when somebody only logs in, and then ask for a finger.
@MainActor
final class VaultWindow: NSObject, NSWindowDelegate {
    private let model: VaultModel
    private let left: () -> Void
    private var window: NSWindow?

    init(model: VaultModel, left: @escaping () -> Void) { (self.model, self.left) = (model, left) }

    func open() {
        // With a window it is an app like others, in the Dock and with its menus.
        NSApp.setActivationPolicy(.regular)
        if let window {
            if !window.isVisible { Task { await model.reload() } }
            window.makeKeyAndOrderFront(nil)
        } else {
            window = make()
            window?.makeKeyAndOrderFront(nil)
        }
        NSApp.activate(ignoringOtherApps: true)
    }

    private func make() -> NSWindow {
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 420, height: 860), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.title = "Telltale vault"
        window.isReleasedWhenClosed = false
        window.contentMinSize = NSSize(width: 380, height: 560)
        window.contentView = NSHostingView(rootView: Content(model: model))
        window.center()
        window.setFrameAutosaveName("vault")
        window.delegate = self
        return window
    }

    func windowWillClose(_ notification: Notification) {
        NSApp.setActivationPolicy(.accessory)
        left()
    }

    /// Somebody may have answered a request, or used their finger, so there can be news.
    func windowDidResignKey(_ notification: Notification) { left() }

    private struct Content: View {
        let model: VaultModel
        @AppStorage("textScale") private var textScale = 1.0
        var body: some View { VaultRoot(model: model).environment(\.textScale, textScale) }
    }
}
