import AppKit
import SwiftUI
import VaultCLI
import VaultUI

/// Options are what the app starts with. One that is not known is an error, so
/// that a slip in --demo or --identity can't show the wrong vault.
struct Options {
    var isDemo = false
    var identity = URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent(".config/telltale/vault-identity.yaml")
    /// Next to the app's own program, where `task vault-app` puts them.
    var telltale = Options.sibling("telltale")

    static func sibling(_ name: String) -> URL {
        URL(fileURLWithPath: Bundle.main.executablePath ?? CommandLine.arguments[0]).deletingLastPathComponent().appendingPathComponent(name)
    }

    init(_ arguments: [String]) throws {
        var rest = arguments[...]
        while let option = rest.popFirst() {
            // macOS adds these when a debugger or Finder starts it.
            if option.hasPrefix("-NS") || option.hasPrefix("-Apple") { _ = rest.popFirst(); continue }
            if option == "--demo" { isDemo = true; continue }
            guard let paths: WritableKeyPath<Options, URL> = ["--identity": \.identity, "--telltale": \.telltale][option] else {
                throw Unavailable("There is no option \(option). Use --demo, --identity or --telltale")
            }
            guard let path = rest.popFirst() else { throw Unavailable("\(option) needs a path") }
            self[keyPath: paths] = URL(fileURLWithPath: (path as NSString).expandingTildeInPath)
        }
    }

    var vault: any QuietVault {
        if isDemo { return DemoVault() }
        return CLIVault(telltale: telltale, identity: identity)
    }
}

final class Delegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        // At login, and when it was started hidden, nobody asked for the window.
        desk.start(quietly: LoginItem.startedApp || NSApp.isHidden)
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        desk.openWindow()
        return false
    }
    func applicationWillTerminate(_ notification: Notification) { desk.stop() }
}

struct VaultApp: App {
    @NSApplicationDelegateAdaptor(Delegate.self) private var delegate
    @AppStorage("textScale") private var textScale = 1.0

    var body: some Scene {
        MenuBarExtra { MenuContent(desk: desk, watcher: desk.watcher) } label: { MenuLabel(watcher: desk.watcher) }
        .menuBarExtraStyle(.window)
        .commands {
            CommandGroup(replacing: .newItem) {
                Button("Close") { NSApp.keyWindow?.performClose(nil) }.keyboardShortcut("w")
            }
            CommandGroup(after: .toolbar) {
                Button("Larger text") { textScale = min(2, textScale + 0.1) }.keyboardShortcut("+")
                Button("Smaller text") { textScale = max(0.8, textScale - 0.1) }.keyboardShortcut("-")
                Button("Usual text size") { textScale = 1 }.keyboardShortcut("0")
            }
        }
    }
}

struct MenuLabel: View {
    @ObservedObject var watcher: VaultWatcher

    var body: some View {
        let text = MenuText(watcher.watch, at: Date())
        HStack {
            Image(systemName: text.symbol)
            Text(text.badge)
        }
        .accessibilityElement(children: .ignore).accessibilityLabel("Telltale vault: \(text.title)")
    }
}

struct MenuContent: View {
    @ObservedObject var desk: Desk
    @ObservedObject var watcher: VaultWatcher

    var body: some View {
        MenuPanel(watch: watcher.watch, isLooking: watcher.isLooking, isDemo: desk.model.client.isDemo, settings: desk.settings, actions: MenuActions(desk.act))
            .task { await desk.refresh() }
    }
}

let options: Options
do {
    options = try Options(Array(CommandLine.arguments.dropFirst()))
} catch {
    FileHandle.standardError.write(Data("telltale-vault-app: \(error.localizedDescription)\n".utf8))
    exit(2)
}
let desk = MainActor.assumeIsolated { Desk(options) }
VaultApp.main()
