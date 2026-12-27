import ImageIO
import SwiftUI

/// The large button at the end of a screen.
struct WideButton: ButtonStyle {
    enum Kind { case primary, strong, onColor, outlined, quiet }
    var kind: Kind
    var color: Tone?
    @Environment(\.palette) private var palette
    @Environment(\.isEnabled) private var isEnabled

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .sized(kind == .quiet ? 16 : 18, .bold)
            .multilineTextAlignment(.center)
            .foregroundStyle(.tone(ink))
            .padding(.horizontal, 12).padding(.vertical, kind == .quiet ? 4 : 10)
            .frame(maxWidth: .infinity, minHeight: kind == .quiet ? 44 : 56)
            .background(RoundedRectangle(cornerRadius: 14).fill(ground))
            .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(.tone(ink), style: StrokeStyle(lineWidth: 2, dash: isEnabled ? [] : [5, 4])).opacity(kind == .outlined || !isEnabled && kind != .quiet ? 1 : 0))
            .opacity(configuration.isPressed ? 0.75 : 1)
            .contentShape(RoundedRectangle(cornerRadius: 14))
    }

    private var ink: Tone {
        if !isEnabled { return palette.quiet }
        switch kind {
        case .primary: return palette.buttonInk
        case .strong: return palette.strongInk
        case .onColor: return Tone(0x131f3b)
        case .outlined, .quiet: return color ?? palette.link
        }
    }

    private var ground: Color {
        if !isEnabled { return .clear }
        switch kind {
        case .primary: return palette.button.color
        case .strong: return palette.strong.color
        case .onColor: return .white
        case .outlined, .quiet: return .clear
        }
    }
}

struct TextLink: ButtonStyle {
    var color: Tone?
    @Environment(\.palette) private var palette
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.sized(16, .semibold).foregroundStyle(.tone(color ?? palette.link)).frame(minHeight: 44).contentShape(Rectangle()).opacity(configuration.isPressed ? 0.6 : 1)
    }
}

struct RowButton: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label.contentShape(Rectangle()).opacity(configuration.isPressed ? 0.6 : 1)
    }
}

struct BackLink: View {
    var title = "Back to requests"
    var color: Tone?
    @EnvironmentObject private var model: VaultModel
    var body: some View {
        Button(title) { model.back() }.buttonStyle(TextLink(color: color)).keyboardShortcut(.cancelAction)
    }
}

/// Names and values of what was signed.
struct Facts: View {
    struct Fact: Identifiable {
        var name, value: String
        var id: String { name }
        init(_ name: String, _ value: String) { (self.name, self.value) = (name, value) }
    }
    var facts: [Fact]
    @Environment(\.palette) private var palette
    @Environment(\.textScale) private var scale
    @Environment(\.dynamicTypeSize) private var type

    var body: some View {
        let isLarge = type.isAccessibilitySize || scale > 1.4
        VStack(alignment: .leading, spacing: 10) {
            ForEach(facts) { fact in
                let layout = isLarge ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2)) : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 12))
                layout {
                    Text(fact.name).sized(16).foregroundStyle(.tone(palette.quiet)).whole().frame(width: isLarge ? nil : 104 * scale, alignment: .leading)
                    Text(fact.value).sized(16, .semibold).whole().frame(maxWidth: .infinity, alignment: .leading).textSelection(.enabled)
                }
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("\(fact.name): \(fact.value)")
            }
        }
    }
}

/// What a client has no source for, or why something went wrong.
struct Notice: View {
    enum Kind { case unavailable, failure, blocked }
    var kind: Kind
    var title: String
    var text: String
    @Environment(\.palette) private var palette

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            Image(systemName: kind == .unavailable ? "minus.circle" : kind == .failure ? "exclamationmark.triangle" : "hand.raised").sized(18, .bold).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text(title).sized(16, .bold).whole()
                Text(text).sized(15).whole().textSelection(.enabled)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .foregroundStyle(.tone(kind == .unavailable ? palette.panelQuiet : palette.danger))
        .padding(14)
        .background(RoundedRectangle(cornerRadius: 14).fill(.tone(palette.theirs)))
        .overlay(RoundedRectangle(cornerRadius: 14).strokeBorder(.tone(kind == .unavailable ? palette.line : palette.danger), lineWidth: kind == .unavailable ? 1 : 2))
        .accessibilityElement(children: .combine)
    }
}

/// Shows what is loaded, or in its place why it is not there.
struct LoadedView<Value: Equatable & Sendable, Content: View>: View {
    var loaded: Loaded<Value>
    var what: String
    @ViewBuilder var content: (Value) -> Content

    var body: some View {
        switch loaded {
        case .loading: ProgressView("Reading").frame(maxWidth: .infinity, minHeight: 80)
        case .ready(let value): content(value)
        case .unavailable(let why): Notice(kind: .unavailable, title: "\(what) not available yet", text: why)
        case .failed(let problem): Notice(kind: .failure, title: "telltale couldn’t read this", text: problem)
        }
    }
}

struct Logo: View {
    /// Nothing for an operation whose service is not known.
    var service: Service?
    var size: CGFloat = 30
    var isOnDark = false
    @Environment(\.colorScheme) private var scheme
    @Environment(\.palette) private var palette

    var body: some View {
        if let service, let image = Self.images[service] {
            // Some logos are black, so a dark ground gives each the same light tile.
            let hasTile = isOnDark || scheme == .dark
            Image(decorative: image, scale: 1).resizable().scaledToFit()
                .padding(hasTile ? size * 0.14 : 0)
                .frame(width: size, height: size)
                .background(RoundedRectangle(cornerRadius: size * 0.22).fill(hasTile ? .white : .clear))
                .accessibilityElement().accessibilityLabel(service.name)
        } else {
            Image(systemName: "key.horizontal").resizable().scaledToFit().padding(size * 0.08).foregroundStyle(.tone(isOnDark ? palette.ringDone : palette.link)).frame(width: size, height: size).accessibilityHidden(true)
        }
    }

    private static let images: [Service: CGImage] = {
        let files: [Service: [UInt8]] = [
            .kubernetes: PackageResources.k8s_png, .aws: PackageResources.aws_png, .googleCloud: PackageResources.gcp_png, .postgres: PackageResources.postgres_png, .github: PackageResources.github_png,
            .cloudflare: PackageResources.cloudflare_png, .mcp: PackageResources.mcp_png, .claude: PackageResources.claude_png, .openai: PackageResources.openai_png, .http: PackageResources.http_png,
        ]
        return files.compactMapValues { bytes in
            CGImageSourceCreateWithData(Data(bytes) as CFData, nil).flatMap { CGImageSourceCreateImageAtIndex($0, 0, nil) }
        }
    }()

    static var known: Set<Service> { Set(images.keys) }
}

/// A row of a list: a logo, what it is, and how it stands.
struct Row<Trailing: View>: View {
    var service: Service?
    var symbol: String?
    var title: String
    var detail: String
    @ViewBuilder var trailing: () -> Trailing
    @Environment(\.palette) private var palette

    var body: some View {
        HStack(spacing: 12) {
            if let symbol {
                Image(systemName: symbol).resizable().scaledToFit().foregroundStyle(.tone(palette.link)).frame(width: 30, height: 26).accessibilityHidden(true)
            } else {
                Logo(service: service)
            }
            VStack(alignment: .leading, spacing: 2) {
                Text(title).sized(16, .semibold).whole()
                Text(detail).sized(14).foregroundStyle(.tone(palette.quiet)).whole()
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            trailing()
        }
        .frame(minHeight: 60)
        .accessibilityElement(children: .combine)
    }
}

struct Rule: View {
    @Environment(\.palette) private var palette
    var body: some View { Rectangle().fill(.tone(palette.line)).frame(height: 1).accessibilityHidden(true) }
}

/// A screen: what scrolls, and what stays at its end.
struct Screen<Content: View, Footer: View>: View {
    var ground: Tone?
    @ViewBuilder var content: () -> Content
    @ViewBuilder var footer: () -> Footer
    @Environment(\.palette) private var palette

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                content().frame(maxWidth: 640, alignment: .leading).frame(maxWidth: .infinity)
            }
            // One that is always there would cut the coloured bands short.
            .scrollIndicators(.never)
            if Footer.self != EmptyView.self {
                if ground == nil { Rule() }
                footer().padding(.horizontal, 20).padding(.vertical, 14).frame(maxWidth: 640).frame(maxWidth: .infinity).layoutPriority(1)
            }
        }
        .background(.tone(ground ?? palette.ground))
    }
}

extension View {
    func heading(_ size: CGFloat = 30) -> some View { sized(size, .heavy).whole().accessibilityAddTraits(.isHeader) }
    func section() -> some View { sized(17, .bold).whole().accessibilityAddTraits(.isHeader) }
}
