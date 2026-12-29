import SwiftUI

/// VaultRoot is the whole app, for a window or a phone.
public struct VaultRoot: View {
    @ObservedObject var model: VaultModel
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(model: VaultModel) { self.model = model }

    public var body: some View {
        VStack(spacing: 0) {
            if model.client.isDemo { DemoMark() }
            ZStack { screen.id(step).transition(.opacity) }
                .animation(reduceMotion ? nil : .easeOut(duration: 0.18), value: step)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            if model.path.isEmpty || model.path == [.all] { TabBar() }
        }
        .environmentObject(model)
        .modifier(Themed())
        .task { await model.reload() }
    }

    private var step: String { "\(model.tab) \(model.path)" }

    @ViewBuilder private var screen: some View {
        switch model.path.last {
        case nil:
            switch model.tab {
            case .requests: RequestsScreen()
            case .shares: SharesScreen()
            case .devices: DevicesScreen()
            }
        case .request: if let review = model.review { RequestScreen(review: review) }
        case .evidence: if let review = model.review { EvidenceScreen(review: review) }
        case .signIn: SignInScreen()
        case .signedIn: SignedInScreen()
        case .all: AllRequestsScreen()
        case .enrol: EnrolScreen()
        case .administrators: if let admins = model.administrators { AdministratorsScreen(admins: admins) }
        }
    }
}

struct DemoMark: View {
    var body: some View {
        Text("Demo. Nothing here is real").sized(13, .bold).foregroundStyle(.black)
            .frame(maxWidth: .infinity, minHeight: 28).background(.tone(Tone(0xffd34d)))
    }
}

struct TabBar: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        VStack(spacing: 0) {
            Rule()
            HStack(spacing: 4) {
                ForEach(Tab.allCases, id: \.self) { tab in
                    let isCurrent = tab == model.tab
                    Button { model.select(tab) } label: {
                        Text(tab.title).sized(15, isCurrent ? .bold : .semibold)
                            .foregroundStyle(.tone(isCurrent ? palette.linkStrong : palette.quiet))
                            .frame(maxWidth: .infinity, minHeight: 48)
                            .background(RoundedRectangle(cornerRadius: 12).fill(isCurrent ? palette.panel.color : .clear))
                    }
                    .buttonStyle(RowButton())
                    .keyboardShortcut(KeyEquivalent(Character("\(tab.rawValue + 1)")), modifiers: .command)
                    .accessibilityAddTraits(isCurrent ? .isSelected : [])
                }
            }
            .padding(.horizontal, 12).padding(.vertical, 6).frame(maxWidth: 640)
        }
        .background(.tone(palette.ground))
    }
}
