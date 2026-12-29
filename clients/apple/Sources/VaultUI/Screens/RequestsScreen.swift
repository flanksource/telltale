import SwiftUI

/// RequestsScreen is the first: what is open, and what came before.
struct RequestsScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 0) {
                TimelineView(.periodic(from: .now, by: 15)) { _ in hero }
                VStack(alignment: .leading, spacing: 16) {
                    if model.signIn.value != nil { signIn }
                    others
                    trips
                    if model.signIn.value == nil { signIn }
                    earlier
                    ledgers
                }
                .padding(20)
            }
        } footer: { EmptyView() }
    }

    private var open: [VaultRequest] { model.overview.value?.open ?? [] }

    /// The one to look at first: the next to close that is known to need this
    /// device, or else the next to close.
    private var first: VaultRequest? {
        let byEnd = open.sorted { $0.expires < $1.expires }
        return byEnd.first { model.contexts[$0.id]?.groups.contains { $0.you != nil && !$0.isMet } == true } ?? byEnd.first
    }

    private var hero: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(alignment: .firstTextBaseline) {
                Text(model.contexts.isEmpty ? "Open requests" : "Waiting for you").heading()
                Spacer()
                Button { Task { await model.reload() } } label: { Text(model.isReading ? "Reading" : "Read again") }
                    .buttonStyle(TextLink(color: palette.heroQuiet)).disabled(model.isReading).keyboardShortcut("r")
            }
            switch model.overview {
            case .loading:
                Text("Reading and checking every ledger. Your \(Wording.device) may ask for your finger.").sized(16).foregroundStyle(.tone(palette.heroQuiet)).whole()
            case .failed(let problem), .unavailable(let problem):
                Text("telltale couldn’t read the ledgers").sized(21, .bold).whole()
                Text(problem).sized(15).foregroundStyle(.tone(palette.heroDanger)).whole().textSelection(.enabled)
                if let startOver = model.startOver { Button("Leave this vault", action: startOver).buttonStyle(TextLink(color: palette.heroQuiet)) }
            case .ready:
                if let first { summary(first) } else { Text("No request is open.").sized(18).whole() }
            }
        }
        .foregroundStyle(.tone(palette.heroInk))
        .padding(.horizontal, 20).padding(.top, 20).padding(.bottom, 24)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(.tone(palette.hero))
    }

    @ViewBuilder private func summary(_ request: VaultRequest) -> some View {
        let context = model.contexts[request.id]
        HStack(alignment: .center, spacing: 20) {
            if let groups = context?.groups {
                Ring(groups: groups, done: palette.ringDone, open: palette.ringOpen) {
                    VStack(spacing: 0) {
                        Text("\(groups.filter(\.isMet).count) of \(groups.count)").font(.system(size: 28, weight: .heavy))
                        Text("groups agree").font(.system(size: 12)).foregroundStyle(.tone(palette.heroQuiet))
                    }
                }
                .frame(width: 136, height: 136)
            } else {
                Logo(service: Service(operation: request.operation), size: 44, isOnDark: true)
            }
            VStack(alignment: .leading, spacing: 6) {
                Text(request.title).sized(21, .bold).whole()
                Text(detail(request, context)).sized(15).foregroundStyle(.tone(palette.heroQuiet)).whole()
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        Button("Review request") { model.open(.request(request.id)) }.buttonStyle(WideButton(kind: .onColor))
    }

    private func detail(_ request: VaultRequest, _ context: RequestContext?) -> String {
        let permits = context?.permits.map { "\($0) only. " } ?? ""
        let asked = context?.asked.map { " \(Wording.ago($0, from: model.now()))" } ?? ""
        return "\(permits)Asked by \(request.by.spaced)\(asked). Closes in \(Wording.remaining(request.expires, from: model.now()))."
    }

    @ViewBuilder private var others: some View {
        let rest = open.filter { $0.id != first?.id }
        if !rest.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                Text(rest.allSatisfy { model.contexts[$0.id]?.settles != nil } ? "Not ready yet" : "Also open").section()
                ForEach(rest) { request in
                    let settles = model.contexts[request.id]?.settles
                    Button { model.open(.request(request.id)) } label: {
                        Row(service: Service(operation: request.operation), symbol: settles == nil ? nil : "waveform.path.ecg", title: request.title,
                            detail: settles == nil ? "Asked by \(request.by.spaced)" : "Settling, so that logs can catch up") {
                            Text(Wording.remaining(settles ?? request.expires, from: model.now(), short: true)).sized(16, .bold).monospacedDigit()
                        }
                    }
                    .buttonStyle(RowButton())
                }
            }
        }
    }

    @ViewBuilder private var trips: some View {
        let events = model.overview.value?.events ?? []
        if !events.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                Text("Canaries that were used").section()
                ForEach(events, id: \.self) { trip in
                    Notice(kind: .blocked, title: "\(trip.vault.plain) is blocked", text: "\(trip.who.plain) used \(trip.canary.plain) on \(Wording.day(trip.when)). It stays blocked until administrators clear it.")
                }
            }
        }
    }

    @ViewBuilder private var signIn: some View {
        if case .ready(nil) = model.signIn { EmptyView() } else {
            VStack(alignment: .leading, spacing: 4) {
                Text("Your own sign-in").section()
                LoadedView(loaded: model.signIn, what: "Your own sign-ins are") { wanted in
                    if let wanted {
                        Button { model.open(.signIn) } label: {
                            Row(service: wanted.service, title: "Sign in to \(wanted.target)", detail: "You asked on \(wanted.device)") {
                                Text("Confirm").sized(15, .bold).foregroundStyle(.tone(palette.buttonInk)).padding(.horizontal, 14).frame(minHeight: 36)
                                    .background(RoundedRectangle(cornerRadius: 10).fill(.tone(palette.button)))
                            }
                        }
                        .buttonStyle(RowButton())
                    }
                }
            }
        }
    }

    private var earlier: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack {
                Text("Earlier today").section()
                Spacer()
                Button("See all") { model.open(.all) }.buttonStyle(TextLink())
            }
            LoadedView(loaded: model.history, what: "Earlier requests are") { all in
                ForEach(all.filter(\.isRecent)) { PastRow(past: $0) }
            }
        }
    }

    @ViewBuilder private var ledgers: some View {
        if let overview = model.overview.value {
            VStack(alignment: .leading, spacing: 4) {
                Text("Ledgers").section()
                ForEach(overview.ledgers, id: \.origin) { head in
                    Text("\(head.organization.plain): \(head.size) entries checked, \(head.isProduction ? "production" : "a test ledger")").sized(14).foregroundStyle(.tone(palette.quiet)).whole()
                }
                if let at = model.readAt { Text("Read at \(Wording.exact(at))").sized(14).foregroundStyle(.tone(palette.quiet)) }
                if !overview.ignored.isEmpty {
                    Notice(kind: .blocked, title: "\(overview.ignored.count) statements were ignored", text: overview.ignored.map(\.plain).joined(separator: "\n"))
                }
            }
        }
    }
}

struct PastRow: View {
    var past: PastRequest
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        if let id = past.request {
            Button { model.open(.request(id)) } label: { row }.buttonStyle(RowButton())
        } else {
            row
        }
        Rule()
    }

    private var row: some View {
        Row(service: past.service, title: past.title, detail: past.detail) {
            Text(decision.text).sized(14, .semibold).foregroundStyle(.tone(decision.tone))
        }
    }

    private var decision: (text: String, tone: Tone) {
        switch past.decision {
        case .you: return ("You", palette.link)
        case .together(let who): return (who, palette.panelQuiet)
        case .automatic: return ("Automatic", palette.quiet)
        case .refused: return ("Refused", palette.danger)
        case .ended: return ("Ended", palette.quiet)
        }
    }
}

/// AllRequestsScreen has every kind of request, with the service it is for.
struct AllRequestsScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 0) {
                BackLink()
                Text("All requests").heading().padding(.bottom, 8)
                if model.history.value == nil { open }
                LoadedView(loaded: model.history, what: "Earlier requests are") { all in
                    ForEach(all.filter { !$0.isRecent }) { PastRow(past: $0) }
                }
            }
            .padding(.horizontal, 20).padding(.vertical, 8)
        } footer: { EmptyView() }
    }

    private var open: some View {
        LoadedView(loaded: model.overview, what: "Open requests are") { overview in
            ForEach(overview.open) { request in
                Button { model.open(.request(request.id)) } label: {
                    Row(service: Service(operation: request.operation), title: request.title, detail: "Asked by \(request.by.spaced)") {
                        Text("Open").sized(14, .semibold).foregroundStyle(.tone(palette.link))
                    }
                }
                .buttonStyle(RowButton())
                Rule()
            }
            if overview.open.isEmpty { Text("No request is open.").sized(16).padding(.vertical, 14) }
        }
        .padding(.bottom, 14)
    }
}
