import SwiftUI

/// RequestScreen is one request, as its check and the answer leave it.
struct RequestScreen: View {
    @ObservedObject var review: ReviewModel
    @State private var isRefusing = false

    var body: some View {
        // Each second, so that a request that closes takes its button with it.
        TimelineView(.periodic(from: .now, by: 1)) { _ in
            if case .approved(let receipt) = review.action {
                ApprovedScreen(review: review, receipt: receipt)
            } else if let checked = review.checked.value {
                switch checked.phase(at: review.now()) {
                case .settling(let until) where !review.isAnswered: SettlingScreen(review: review, request: checked.request, until: until, refuse: refuse)
                case .canary(let problem) where !review.isAnswered: CanaryScreen(review: review, request: checked.request, problem: problem, refuse: refuse)
                case let phase: ReviewScreen(review: review, checked: checked, phase: phase, refuse: refuse)
                }
            } else {
                CheckingScreen(review: review)
            }
        }
        .task { await review.check() }
        .sheet(isPresented: $isRefusing) {
            ReasonSheet(title: "Refuse this request", explanation: "Everyone taking part will see your reason.", action: "Refuse") { _, reason in
                await review.refuse(reason: reason)
            }
        }
    }

    private func refuse() { isRefusing = true }
}

extension ReviewModel {
    var isAnswered: Bool {
        if case .refused = action { return true }
        return false
    }
}

struct CheckingScreen: View {
    @ObservedObject var review: ReviewModel

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 18) {
                BackLink()
                Text("Checking the request").heading()
                LoadedView(loaded: review.checked, what: "This request is") { _ in EmptyView() }
                if !review.isBusy {
                    Button("Check again") { Task { await review.check() } }.buttonStyle(WideButton(kind: .strong))
                }
            }
            .padding(.horizontal, 20).padding(.vertical, 8)
        } footer: { EmptyView() }
    }
}

struct ReviewScreen: View {
    @ObservedObject var review: ReviewModel
    var checked: CheckedRequest
    var phase: Phase
    var refuse: () -> Void
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    private var request: VaultRequest { checked.request }

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 18) {
                BackLink()
                Text(request.title).heading()
                standing
                Facts(facts: request.facts(review.context.value, now: review.now()))
                evidence
                agreement
                refusals
            }
            .padding(.horizontal, 20).padding(.vertical, 8)
        } footer: { answer }
    }

    @ViewBuilder private var standing: some View {
        switch review.action {
        case .failed(let problem):
            Notice(kind: .failure, title: "telltale stopped. Check again before you answer", text: problem)
        case .refused(let reason):
            Notice(kind: .blocked, title: "You refused this", text: reason.isEmpty ? "You gave no reason." : "“\(reason.plain)”")
        default:
            switch phase {
            case .open, .settling, .canary: EmptyView()
            case .waiting(let problem): Notice(kind: .blocked, title: "It can’t be approved yet", text: problem.plain)
            case .blocked(let problem): Notice(kind: .blocked, title: "It can’t be approved here", text: problem.plain)
            case .refused(let by, let reason): Notice(kind: .blocked, title: "\(by.plain) refused to do it", text: reason.plain)
            case .expired: Notice(kind: .blocked, title: "The request is closed", text: "It was open until \(Wording.day(request.expires)). Whoever asked has to ask again.")
            case .done: Notice(kind: .unavailable, title: "The vault has finished", text: "Its result, or its error, went only to \(request.by.spaced).")
            }
        }
    }

    @ViewBuilder private var evidence: some View {
        if checked.problem == nil, phase == .open {
            Button { model.open(.evidence) } label: {
                HStack(spacing: 14) {
                    Image(systemName: "checkmark.shield").sized(28).foregroundStyle(.tone(palette.link)).accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: 2) {
                        Text("This \(Wording.device) checked the evidence").sized(16, .bold).whole()
                        Text(seen).sized(14).foregroundStyle(.tone(palette.panelQuiet)).whole()
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    Text("View").sized(15, .bold).foregroundStyle(.tone(palette.linkStrong))
                }
                .padding(.horizontal, 16).padding(.vertical, 12).frame(minHeight: 72)
                .background(RoundedRectangle(cornerRadius: 14).fill(.tone(palette.panel)))
            }
            .buttonStyle(RowButton())
        }
    }

    private var seen: String {
        guard let observers = review.evidence.value?.observers, let last = observers.map(\.at).max() else {
            return "telltale found no problem\(review.checkedAt.map { " at \(Wording.exact($0))" } ?? "")"
        }
        let others = observers.filter(\.independent).count
        return "\(observers.count) observers, \(others) independent, \(Wording.ago(last, from: review.now()))"
    }

    @ViewBuilder private var agreement: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("Who has agreed").section()
            if let groups = review.context.value?.groups {
                GroupPanels(groups: groups)
            } else {
                if request.agreed.isEmpty { Text("Nobody has given a share yet.").sized(16).whole() }
                Facts(facts: request.agreed.sorted { $0.key < $1.key }.map { .init($0.key.plain, $0.value.joined(separator: ", ").plain) })
                if case .unavailable(let why) = review.context {
                    Text(why).sized(14).foregroundStyle(.tone(palette.quiet)).whole()
                }
            }
        }
    }

    @ViewBuilder private var refusals: some View {
        let refused = request.refused.filter { $0.key != request.executor }.sorted { $0.key < $1.key }
        if !refused.isEmpty {
            VStack(alignment: .leading, spacing: 10) {
                Text("Who has refused").section()
                Facts(facts: refused.map { .init($0.key.plain, $0.value.isEmpty ? "No reason" : $0.value.plain) })
            }
        }
    }

    @ViewBuilder private var answer: some View {
        VStack(spacing: 8) {
            if review.isAnswered {
                Button("Done") { model.home() }.buttonStyle(WideButton(kind: .strong))
            } else {
                Button { Task { await review.approve() } } label: { Label(approveTitle, systemImage: review.client.biometrics == nil ? "signature" : "touchid") }
                    .buttonStyle(WideButton(kind: .primary)).disabled(!review.mayApprove).keyboardShortcut(.return, modifiers: .command)
                    .accessibilityHint(review.mayApprove ? "Gives your share for this request" : "It can’t be approved now")
                if phase != .open || review.action != .none, !review.isBusy {
                    Button("Check again") { Task { await review.check() } }.buttonStyle(WideButton(kind: .quiet))
                }
                Button(review.action == .refusing ? "Refusing" : "Refuse", action: refuse).buttonStyle(WideButton(kind: .quiet, color: palette.danger)).disabled(!review.mayRefuse)
            }
        }
    }

    private var approveTitle: String {
        if review.action == .approving { return "Approving. Follow what your \(Wording.device) asks" }
        return review.client.biometrics.map { "Approve with \($0)" } ?? "Approve"
    }
}

extension VaultRequest {
    /// Everything that was signed, in full.
    func facts(_ context: RequestContext?, now: Date) -> [Facts.Fact] {
        var facts = [Facts.Fact("Operation", operation.plain)]
        facts += inputs.map { .init($0.name.prefix(1).uppercased() + $0.name.dropFirst(), $0.value) }
        if let permits = context?.permits { facts.append(.init("Can do", permits)) }
        facts.append(.init("Secret used", secret.plain + (context?.version.map { ", version \($0)" } ?? "")))
        facts.append(.init("Asked by", by.spaced))
        facts.append(.init("Reason", reason.isEmpty ? "None was given" : reason.plain))
        facts.append(.init("Done by", "\(executor.spaced), a cloud vault"))
        facts.append(.init("Closes in", now < expires ? Wording.remaining(expires, from: now) : "Closed"))
        return facts
    }
}

/// ApprovedScreen says what is known after a share was given, and no more.
struct ApprovedScreen: View {
    @ObservedObject var review: ReviewModel
    var receipt: Receipt
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen(ground: palette.approved) {
            VStack(alignment: .leading, spacing: 22) {
                Group {
                    if receipt.complete, let groups = review.context.value?.groups {
                        Ring(groups: groups.map(\.met), done: palette.approvedRing, open: palette.track, yours: Tone(0xffffff)) { check(96) }
                            .frame(width: 264, height: 264)
                    } else {
                        check(120).frame(height: 180)
                    }
                }
                .frame(maxWidth: .infinity)
                VStack(alignment: .leading, spacing: 8) {
                    Text(receipt.title).heading(36)
                    Text(receipt.message).sized(17).whole()
                }
                VStack(spacing: 12) {
                    ForEach(receipt.steps, id: \.label) { step in
                        HStack(alignment: .firstTextBaseline) {
                            Text(step.label).sized(16).whole()
                            Spacer()
                            Text(step.at.map(Wording.exact) ?? "Yes").sized(16, .bold).monospacedDigit()
                        }
                        .accessibilityElement(children: .combine)
                    }
                }
                if !receipt.complete { result }
            }
            .foregroundStyle(.white)
            .padding(.horizontal, 24).padding(.top, 40).padding(.bottom, 20)
        } footer: {
            VStack(spacing: 8) {
                Button("Done") { Task { model.home(); await model.reload() } }.buttonStyle(WideButton(kind: .onColor))
                if !receipt.complete, review.checked.value?.request.done != true {
                    Button("See if the vault has finished") { Task { await review.check() } }.buttonStyle(WideButton(kind: .quiet, color: Tone(0xffffff))).disabled(review.isBusy)
                }
            }
        }
    }

    private func check(_ size: CGFloat) -> some View {
        Image(systemName: "checkmark").font(.system(size: size * 0.8, weight: .bold)).foregroundStyle(.white).accessibilityHidden(true)
    }

    @ViewBuilder private var result: some View {
        switch review.checked {
        case .ready(let checked) where checked.request.done:
            Text("The vault has finished. Its result, or its error, went only to \(checked.request.by.spaced).").sized(16, .semibold).whole()
        case .failed(let problem): Text(problem).sized(15).whole().textSelection(.enabled)
        case .loading: ProgressView().tint(.white)
        default: EmptyView()
        }
    }
}

extension HolderGroup {
    var met: HolderGroup {
        var group = self
        group.agreed = Array(members.prefix(max(need, agreed.count)))
        return group
    }
}

/// SettlingScreen counts down to when a request can be checked again. It never
/// opens the request itself.
struct SettlingScreen: View {
    @ObservedObject var review: ReviewModel
    var request: VaultRequest
    var until: Date
    var refuse: () -> Void
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        let now = review.now()
        Screen {
            VStack(alignment: .leading, spacing: 24) {
                VStack(alignment: .leading, spacing: 8) {
                    BackLink()
                    Text(request.title).heading()
                    Text("Asked by \(request.by.spaced), to be done by \(request.executor.spaced)").sized(16).foregroundStyle(.tone(palette.quiet)).whole()
                }
                .padding(.horizontal, 20)
                countdown(now)
                VStack(alignment: .leading, spacing: 24) {
                    if case .failed(let problem) = review.action { Notice(kind: .failure, title: "telltale stopped", text: problem) }
                    Facts(facts: request.facts(review.context.value, now: now))
                    paragraph("Why this one waits", "Cloud logs arrive late. Waiting lets observers see whether anyone changed the vault before asking for this.")
                    paragraph("Not expecting this?", "You can refuse now. Everyone taking part will see your reason.")
                }
                .padding(.horizontal, 20)
            }
            .padding(.vertical, 8)
        } footer: {
            VStack(spacing: 8) {
                if now < until {
                    Button("Notify me at \(Wording.time(until))") {}.buttonStyle(WideButton(kind: .strong)).disabled(true)
                    Text("Notifications are not available yet. Come back at \(Wording.time(until)).").sized(14).foregroundStyle(.tone(palette.quiet))
                } else {
                    Button("Check again") { Task { await review.check() } }.buttonStyle(WideButton(kind: .strong)).disabled(review.isBusy)
                }
                Button("Refuse now", action: refuse).buttonStyle(WideButton(kind: .quiet, color: palette.danger)).disabled(!review.mayRefuse)
            }
        }
    }

    private func paragraph(_ title: String, _ text: String) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title).sized(19, .bold).whole().accessibilityAddTraits(.isHeader)
            Text(text).sized(16).whole()
        }
    }

    private func countdown(_ now: Date) -> some View {
        let left = until.timeIntervalSince(now)
        return VStack(alignment: .leading, spacing: 14) {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Text(Wording.clock(left)).sized(68, .heavy).monospacedDigit().lineLimit(1).minimumScaleFactor(0.5)
                Text(left > 0 ? "until you can approve" : "Check it again now").sized(16, .semibold).whole()
            }
            .accessibilityElement(children: .combine)
            if let asked = review.context.value?.asked, until > asked {
                let passed = min(1, max(0, now.timeIntervalSince(asked) / until.timeIntervalSince(asked)))
                GeometryReader { space in
                    Capsule().fill(.tone(palette.track)).overlay(alignment: .leading) { Capsule().fill(.tone(palette.link)).frame(width: space.size.width * passed) }
                }
                .frame(height: 14)
                .accessibilityElement().accessibilityLabel("\(Int(passed * 100)) percent of the wait has passed")
            }
            HStack {
                if let asked = review.context.value?.asked { Text("Asked \(Wording.time(asked))") }
                Spacer()
                Text("Opens \(Wording.time(until))")
            }
            .sized(14).foregroundStyle(.tone(palette.panelQuiet))
        }
        .padding(.horizontal, 20).padding(.vertical, 26).background(.tone(palette.panel))
    }
}

/// CanaryScreen is a request whose vault somebody may have broken into.
struct CanaryScreen: View {
    @ObservedObject var review: ReviewModel
    var request: VaultRequest
    var problem: String
    var refuse: () -> Void
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 22) {
                VStack(alignment: .leading, spacing: 14) {
                    BackLink(color: Tone(0xffffff))
                    Canary().frame(width: 104, height: 104).accessibilityElement().accessibilityLabel("A canary")
                    Text("Your \(Wording.device) won’t approve this").heading(32)
                    Text("Someone used a canary on \(request.executor.spaced). That secret exists only to be a trap, so nobody should ever touch it.").sized(17).whole()
                }
                .foregroundStyle(.white).padding(.horizontal, 20).padding(.top, 8).padding(.bottom, 26)
                .frame(maxWidth: .infinity, alignment: .leading).background(.tone(palette.alarm))
                VStack(alignment: .leading, spacing: 22) {
                    if case .failed(let problem) = review.action { Notice(kind: .failure, title: "telltale stopped", text: problem) }
                    ForEach(model.trips(of: request.executor), id: \.event) { trip in
                        Facts(facts: [.init("Used by", trip.who.plain), .init("When", Wording.day(trip.when)), .init("Canary", trip.canary.plain)])
                    }
                    VStack(alignment: .leading, spacing: 8) {
                        Text("What happens now").sized(19, .bold).accessibilityAddTraits(.isHeader)
                        Text("\(request.executor.spaced) stays blocked until administrators of every affected organization clear it. Time alone never clears it. Tell an administrator of yours.").sized(16).whole()
                    }
                    VStack(alignment: .leading, spacing: 10) {
                        Text("What was asked").sized(19, .bold).accessibilityAddTraits(.isHeader)
                        Facts(facts: request.facts(review.context.value, now: review.now()))
                    }
                    Text("telltale says: \(problem.plain)").sized(14).foregroundStyle(.tone(palette.quiet)).whole().textSelection(.enabled)
                }
                .padding(.horizontal, 20).padding(.bottom, 20)
            }
        } footer: {
            VStack(spacing: 8) {
                Button("Refuse, and tell everyone why", action: refuse).buttonStyle(WideButton(kind: .strong)).disabled(!review.mayRefuse)
                Button("Check again") { Task { await review.check() } }.buttonStyle(WideButton(kind: .quiet)).disabled(review.isBusy)
            }
        }
    }
}

/// The design's canary, on a perch.
struct Canary: View {
    var body: some View {
        Canvas { context, size in
            context.scaleBy(x: size.width / 104, y: size.height / 104)
            let yellow = Color(red: 1, green: 0.827, blue: 0.302), wing = Color(red: 0.949, green: 0.725, blue: 0.122)
            func path(_ make: (inout Path) -> Void) -> Path { Path { make(&$0) } }
            context.stroke(path { $0.move(to: .init(x: 14, y: 74)); $0.addLine(to: .init(x: 90, y: 74)) }, with: .color(.white), style: .init(lineWidth: 6, lineCap: .round))
            context.fill(path {
                $0.move(to: .init(x: 30, y: 60))
                $0.addCurve(to: .init(x: 60, y: 26), control1: .init(x: 30, y: 40), control2: .init(x: 42, y: 26))
                $0.addCurve(to: .init(x: 80, y: 45), control1: .init(x: 72, y: 26), control2: .init(x: 80, y: 34))
                $0.addCurve(to: .init(x: 48, y: 72), control1: .init(x: 80, y: 61), control2: .init(x: 66, y: 72))
                $0.addCurve(to: .init(x: 30, y: 60), control1: .init(x: 38, y: 72), control2: .init(x: 30, y: 68))
            }, with: .color(yellow))
            context.fill(path { $0.addLines([.init(x: 34, y: 58), .init(x: 12, y: 66), .init(x: 32, y: 72)]) }, with: .color(wing))
            context.fill(path {
                $0.move(to: .init(x: 40, y: 52))
                $0.addCurve(to: .init(x: 66, y: 56), control1: .init(x: 50, y: 46), control2: .init(x: 62, y: 48))
                $0.addCurve(to: .init(x: 40, y: 52), control1: .init(x: 60, y: 65), control2: .init(x: 46, y: 67))
            }, with: .color(wing))
            context.fill(path { $0.addLines([.init(x: 79, y: 38), .init(x: 93, y: 43), .init(x: 79, y: 48)]) }, with: .color(.white))
            context.fill(Path(ellipseIn: CGRect(x: 65.4, y: 35.4, width: 7.2, height: 7.2)), with: .color(Tone(0x131f3b).color))
            context.stroke(path {
                $0.move(to: .init(x: 50, y: 72)); $0.addLine(to: .init(x: 50, y: 81))
                $0.move(to: .init(x: 58, y: 71)); $0.addLine(to: .init(x: 58, y: 81))
            }, with: .color(.white), style: .init(lineWidth: 4, lineCap: .round))
        }
    }
}

/// ReasonSheet asks why, and for whom if that is not known yet.
struct ReasonSheet: View {
    var title: String
    var explanation: String
    var action: String
    /// Asks for this first, such as the name of a device.
    var subject: String?
    var run: (String, String) async -> Void
    @State private var name = ""
    @State private var reason = ""
    @Environment(\.dismiss) private var dismiss
    @Environment(\.palette) private var palette

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(title).heading(24)
            Text(explanation).sized(16).whole()
            if let subject { TextField(subject, text: $name).textFieldStyle(.roundedBorder).sized(16) }
            TextField("Reason", text: $reason, axis: .vertical).lineLimit(2...5).textFieldStyle(.roundedBorder).sized(16)
            Button(action) {
                dismiss()
                Task { await run(name.trimmingCharacters(in: .whitespaces), reason) }
            }
            .buttonStyle(WideButton(kind: .outlined, color: palette.danger))
            .disabled(reason.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || subject != nil && !name.contains("/"))
            Button("Cancel") { dismiss() }.buttonStyle(WideButton(kind: .quiet)).keyboardShortcut(.cancelAction)
        }
        .padding(20).frame(minWidth: 340, idealWidth: 380).modifier(Themed())
    }
}
