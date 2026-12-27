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
    var helper = Options.sibling("telltale-enclave")

    static func sibling(_ name: String) -> URL {
        URL(fileURLWithPath: Bundle.main.executablePath ?? CommandLine.arguments[0]).deletingLastPathComponent().appendingPathComponent(name)
    }

    init(_ arguments: [String]) throws {
        var rest = arguments[...]
        while let option = rest.popFirst() {
            // macOS adds these when a debugger or Finder starts it.
            if option.hasPrefix("-NS") || option.hasPrefix("-Apple") { _ = rest.popFirst(); continue }
            if option == "--demo" { isDemo = true; continue }
            guard let paths: WritableKeyPath<Options, URL> = ["--identity": \.identity, "--telltale": \.telltale, "--enclave": \.helper][option] else {
                throw Unavailable("There is no option \(option). Use --demo, --identity, --telltale or --enclave")
            }
            guard let path = rest.popFirst() else { throw Unavailable("\(option) needs a path") }
            self[keyPath: paths] = URL(fileURLWithPath: (path as NSString).expandingTildeInPath)
        }
    }

    var client: any VaultClient {
        if isDemo { return DemoVault() }
        return CLIVault(telltale: telltale, identity: identity, helper: helper)
    }
}

final class Delegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) {
        // Without a bundle, macOS takes it for a command.
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

struct VaultApp: App {
    @NSApplicationDelegateAdaptor(Delegate.self) private var delegate
    @StateObject private var model = VaultModel(client: options.client)
    @AppStorage("textScale") private var textScale = 1.0

    var body: some Scene {
        Window("Telltale vault", id: "vault") {
            VaultRoot(model: model).environment(\.textScale, textScale).frame(minWidth: 380, minHeight: 560)
        }
        .defaultSize(width: 420, height: 860)
        .commands {
            CommandGroup(after: .toolbar) {
                Button("Larger text") { textScale = min(2, textScale + 0.1) }.keyboardShortcut("+")
                Button("Smaller text") { textScale = max(0.8, textScale - 0.1) }.keyboardShortcut("-")
                Button("Usual text size") { textScale = 1 }.keyboardShortcut("0")
            }
        }
    }
}

let options: Options
do {
    options = try Options(Array(CommandLine.arguments.dropFirst()))
} catch {
    FileHandle.standardError.write(Data("telltale-vault-app: \(error.localizedDescription)\n".utf8))
    exit(2)
}
VaultApp.main()
