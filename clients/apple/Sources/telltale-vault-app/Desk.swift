import AppKit
import Combine
import VaultCLI
import VaultUI

/// Desk is the app while it runs: the vault, who watches it, its window and its pages.
@MainActor
final class Desk: ObservableObject {
    let model: VaultModel
    let watcher: VaultWatcher
    let server: TelltaleServer
    @Published private(set) var settings = MenuSettings()

    private let vault: any QuietVault
    private let notifier: SystemNotifier?
    private lazy var window = VaultWindow(model: model) { [watcher] in Task { await watcher.look() } }
    private var following: Set<AnyCancellable> = []
    /// The page to open once the server has it.
    private var wanted: TelltalePage?
    private var knownCode: String?

    init(_ options: Options) {
        vault = options.vault
        // The demo changes nothing on this Mac. Without a bundle, macOS has no notifications.
        let isReal = !options.isDemo && Bundle.main.bundleIdentifier != nil
        notifier = isReal ? SystemNotifier() : nil
        model = VaultModel(client: vault)
        watcher = VaultWatcher(vault: vault, notifier: notifier, store: .standard)
        server = TelltaleServer(telltale: options.telltale)
        notifier?.open = { [weak self] in self?.open($0) }
        model.$overview.sink { [watcher] read in Task { await watcher.saw(read) } }.store(in: &following)
        server.$state.combineLatest(server.$code).sink { [weak self] state, code in self?.show(state, code) }.store(in: &following)
    }

    func start(quietly: Bool) {
        if notifier != nil, LoginWish.take(from: .standard) { settings.loginProblem = LoginItem.set(true) }
        if !quietly { window.open() }
        Task { await watcher.look() }
    }

    func stop() {
        watcher.stop()
        (vault as? CLIVault)?.stop()
        server.stop()
    }

    func openWindow() { window.open() }

    func open(_ request: String) {
        model.home()
        model.open(.request(request))
        window.open()
    }

    /// Reads what can change in System Settings.
    func refresh() async {
        guard let notifier else { return }
        let login = LoginItem.settings
        settings.opensAtLogin = login.opensAtLogin
        // Why it could not be turned on stays until it is on, or somebody tries again.
        settings.loginProblem = login.opensAtLogin == true ? nil : login.loginProblem ?? settings.loginProblem
        settings.hasNoNotifications = await notifier.isRefused()
    }

    func act(_ action: MenuActions.Action) {
        switch action {
        case .request(let id): open(id)
        case .vault: window.open()
        case .page(let page):
            wanted = page
            server.start()
            show(server.state, server.code)
        case .copyCode: copyCode()
        case .closePages: server.stop()
        case .opensAtLogin(let opens): setLogin(opens)
        case .notifications: NSWorkspace.shared.open(URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension")!)
        case .look: Task { await watcher.look() }
        case .unlock: Task { await watcher.unlock() }
        case .quit: NSApp.terminate(nil)
        }
    }

    private func setLogin(_ opens: Bool) {
        settings.loginProblem = LoginItem.set(opens)
        Task { await refresh() }
    }

    private func show(_ state: TelltaleServer.State, _ code: String?) {
        settings.hasCode = code != nil
        (settings.arePagesOpen, settings.pagesProblem) = (false, nil)
        switch state {
        case .running(let url):
            settings.arePagesOpen = true
            guard let page = wanted, let code else { return }
            wanted = nil
            // The alert would keep whoever publishes this waiting.
            Task { visit(url.appendingPathComponent(page.path), code: code) }
        case .failed(let problem): (settings.pagesProblem, wanted) = (problem, nil)
        case .stopped, .starting: break
        }
    }

    private func visit(_ page: URL, code: String) {
        if knownCode != code {
            NSApp.activate(ignoringOtherApps: true)
            let alert = NSAlert()
            alert.messageText = "This page asks for a code"
            alert.informativeText = "Paste it once in the browser: \(code)\n\nOnly this Mac can open the page. It is there until you quit the app or stop it in the menu."
            alert.addButton(withTitle: "Copy code and open")
            alert.addButton(withTitle: "Cancel")
            guard alert.runModal() == .alertFirstButtonReturn else { return }
            knownCode = code
            copyCode()
        }
        NSWorkspace.shared.open(page)
    }

    private func copyCode() {
        guard let code = server.code else { return }
        let board = NSPasteboard.general
        board.clearContents()
        board.setString(code, forType: .string)
        // Clipboard managers keep nothing that has this type.
        board.setString("", forType: NSPasteboard.PasteboardType("org.nspasteboard.ConcealedType"))
    }
}
