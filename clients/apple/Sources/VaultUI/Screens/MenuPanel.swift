#if os(macOS)
import SwiftUI

/// TelltalePage is a page of Telltale's web workspace about access or the vault.
public enum TelltalePage: String, CaseIterable, Sendable {
    case access, vault

    public var path: String { "/setup/\(rawValue)" }
    var title: String { self == .access ? "Set up an access broker" : "Set up a vault’s ledger" }
}

/// MenuSettings are what the menu shows beside the requests.
public struct MenuSettings: Equatable, Sendable {
    /// Nothing where it can't be chosen, as in the demo.
    public var opensAtLogin: Bool?
    public var loginProblem: String?
    /// Somebody turned them off.
    public var hasNoNotifications = false
    public var arePagesOpen = false
    public var hasCode = false
    public var pagesProblem: String?

    public init(opensAtLogin: Bool? = nil, loginProblem: String? = nil) { (self.opensAtLogin, self.loginProblem) = (opensAtLogin, loginProblem) }
}

public struct MenuActions {
    public enum Action: Equatable, Sendable {
        case request(String), vault, page(TelltalePage), copyCode, closePages, opensAtLogin(Bool), quit, look, unlock, notifications
    }
    var act: (Action) -> Void
    public init(_ act: @escaping (Action) -> Void) { self.act = act }
}

/// MenuPanel is what the menu bar item opens. It has no way to approve: that takes the
/// review screen, which shows everything that was signed.
public struct MenuPanel: View {
    var watch: Watch
    var isLooking: Bool
    var isDemo: Bool
    var settings: MenuSettings
    var actions: MenuActions
    let now: () -> Date

    public init(watch: Watch, isLooking: Bool, isDemo: Bool, settings: MenuSettings, actions: MenuActions, now: @escaping () -> Date = { Date() }) {
        (self.watch, self.isLooking, self.isDemo, self.settings, self.actions, self.now) = (watch, isLooking, isDemo, settings, actions, now)
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if isDemo { DemoMark() }
            TimelineView(.periodic(from: .now, by: 15)) { _ in MenuRequests(watch: watch, isLooking: isLooking, actions: actions, now: now()) }
            Rule()
            VStack(alignment: .leading, spacing: 2) {
                MenuButton("Open Telltale vault", "macwindow") { actions.act(.vault) }
                pages
            }
            .padding(8)
            Rule()
            VStack(alignment: .leading, spacing: 2) {
                login
                if settings.hasNoNotifications { MenuButton("Notifications are off. Open System Settings", "bell.slash") { actions.act(.notifications) } }
                MenuButton("Quit Telltale vault", "power") { actions.act(.quit) }.keyboardShortcut("q")
            }
            .padding(8)
        }
        .frame(width: 340)
        .modifier(Themed())
    }

    @ViewBuilder private var pages: some View {
        ForEach(TelltalePage.allCases, id: \.self) { page in
            MenuButton("\(page.title) in the browser", "safari") { actions.act(.page(page)) }
        }
        if settings.hasCode { MenuButton("Copy the code for these pages", "doc.on.doc") { actions.act(.copyCode) } }
        if settings.arePagesOpen { MenuButton("Stop serving these pages", "stop.circle") { actions.act(.closePages) } }
        if let problem = settings.pagesProblem { MenuProblem(text: problem) }
    }

    @ViewBuilder private var login: some View {
        if let opens = settings.opensAtLogin {
            Toggle("Open when you log in", isOn: Binding(get: { opens }, set: { actions.act(.opensAtLogin($0)) }))
                .toggleStyle(.checkbox).sized(14).padding(.horizontal, 8).frame(minHeight: 28)
        }
        if let problem = settings.loginProblem { MenuProblem(text: problem) }
    }
}

private struct MenuProblem: View {
    var text: String
    @Environment(\.palette) private var palette
    var body: some View { Text(text).sized(12).foregroundStyle(.tone(palette.danger)).whole().textSelection(.enabled).padding(.horizontal, 8).padding(.bottom, 4) }
}

private struct MenuRequests: View {
    /// More than this would not fit a small screen. The window has them all.
    static let most = 5
    var watch: Watch
    var isLooking: Bool
    var actions: MenuActions
    var now: Date
    @Environment(\.palette) private var palette

    var body: some View {
        let text = MenuText(watch, at: now), waiting = watch.waiting(at: now) ?? []
        VStack(alignment: .leading, spacing: 6) {
            Text(text.title).sized(16, .bold).whole().accessibilityAddTraits(.isHeader)
            if let detail = text.detail { Text(detail).sized(13).foregroundStyle(.tone(palette.quiet)).whole().textSelection(.enabled) }
            ForEach(waiting.prefix(Self.most).map(MenuRow.init)) { row in
                Button { actions.act(.request(row.id)) } label: { MenuRequest(row: row, now: now) }.buttonStyle(MenuHover()).padding(.horizontal, -8)
            }
            if waiting.count > Self.most { Text("And \(waiting.count - Self.most) more in the window").sized(13).foregroundStyle(.tone(palette.quiet)) }
            HStack {
                if watch.state == .locked {
                    Button("Unlock with Touch ID") { actions.act(.unlock) }
                } else if watch.state != .noVault {
                    Button(isLooking ? "Looking" : "Look again") { actions.act(.look) }
                }
                Spacer()
                if let at = watch.lookedAt { Text("Looked at \(Wording.time(at))").sized(12).foregroundStyle(.tone(palette.quiet)) }
            }
            .controlSize(.small).disabled(isLooking)
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct MenuRequest: View {
    var row: MenuRow
    var now: Date
    @Environment(\.palette) private var palette

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(alignment: .firstTextBaseline) {
                Text(row.title).sized(14, .semibold).whole()
                Spacer(minLength: 8)
                Text(Wording.remaining(row.closes, from: now, short: true)).sized(13, .semibold).monospacedDigit().foregroundStyle(.tone(palette.link))
            }
            Text(row.by).sized(13).foregroundStyle(.tone(palette.quiet)).whole()
            Text(row.why).sized(13).foregroundStyle(.tone(palette.quiet)).whole()
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
        .accessibilityHint("Opens it for review")
    }
}

private struct MenuButton: View {
    var title, symbol: String
    var action: () -> Void

    init(_ title: String, _ symbol: String, action: @escaping () -> Void) { (self.title, self.symbol, self.action) = (title, symbol, action) }

    var body: some View {
        Button(action: action) {
            Label { Text(title).sized(14).whole() } icon: { Image(systemName: symbol).frame(width: 18) }.frame(maxWidth: .infinity, minHeight: 20, alignment: .leading)
        }
        .buttonStyle(MenuHover())
    }
}

private struct MenuHover: ButtonStyle {
    @State private var isOver = false
    @Environment(\.palette) private var palette

    func makeBody(configuration: Configuration) -> some View {
        configuration.label.padding(.horizontal, 8).padding(.vertical, 4)
            .background(RoundedRectangle(cornerRadius: 6).fill(isOver || configuration.isPressed ? palette.panel.color : .clear))
            .contentShape(Rectangle())
            .onHover { isOver = $0 }
    }
}
#endif
