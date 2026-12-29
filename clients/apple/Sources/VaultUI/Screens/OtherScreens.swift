import SwiftUI

/// EvidenceScreen is why a vault can be trusted with this request.
struct EvidenceScreen: View {
    @ObservedObject var review: ReviewModel
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 18) {
                VStack(alignment: .leading, spacing: 8) {
                    BackLink(title: "Back to request")
                    Text(title).heading()
                    if review.checked.value != nil {
                        Text("Your \(Wording.device) checked every signature itself. No server told it the answer.").sized(16).foregroundStyle(.tone(palette.quiet)).whole()
                    }
                }
                .padding(.horizontal, 20)
                if let evidence = review.evidence.value {
                    observers(evidence.observers)
                    checks(evidence.checks).padding(.horizontal, 20)
                } else {
                    VStack(alignment: .leading, spacing: 14) {
                        result
                        LoadedView(loaded: review.evidence, what: "The separate checks are") { _ in EmptyView() }
                    }
                    .padding(.horizontal, 20)
                }
                ledgers.padding(.horizontal, 20)
            }
            .padding(.vertical, 8)
        } footer: { EmptyView() }
    }

    private var title: String {
        guard let checked = review.checked.value else { return "Evidence" }
        let vault = checked.request.executor.member.plain
        return checked.problem == nil ? "Why \(vault) can be trusted" : "What was checked of \(vault)"
    }

    @ViewBuilder private var result: some View {
        if let checked = review.checked.value, let at = review.checkedAt {
            if let problem = checked.problem {
                Notice(kind: .blocked, title: "telltale found a problem at \(Wording.exact(at))", text: problem.plain)
            } else {
                HStack(alignment: .top, spacing: 14) {
                    Mark(passed: true)
                    Text("telltale checked the request against the policy at \(Wording.exact(at)), and found no problem. It checks everything again when you approve.").sized(16).whole()
                }
            }
        }
    }

    private func observers(_ all: [Evidence.Observer]) -> some View {
        HStack(alignment: .top, spacing: 12) {
            ForEach(all) { observer in
                VStack(alignment: .leading, spacing: 2) {
                    Text(observer.name).sized(16, .bold).whole()
                    Text("\(observer.independent ? "Independent" : "Same side"), \(Wording.ago(observer.at, from: review.now()))").sized(14).foregroundStyle(.tone(palette.panelQuiet)).whole()
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityElement(children: .combine)
            }
        }
        .padding(.horizontal, 20).padding(.vertical, 14).background(.tone(palette.panel))
    }

    private func checks(_ all: [Evidence.Check]) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(all) { check in
                HStack(alignment: .top, spacing: 14) {
                    Mark(passed: check.passed)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(check.name).sized(16, .bold).whole()
                        Text(check.detail).sized(14).foregroundStyle(.tone(palette.quiet)).whole()
                    }
                }
                .padding(.vertical, 8)
                .accessibilityElement(children: .combine)
                Rule()
            }
        }
    }

    @ViewBuilder private var ledgers: some View {
        if let heads = model.overview.value?.ledgers {
            Text(heads.map { "Ledger of \($0.organization.plain): position \($0.size.formatted())." }.joined(separator: "\n")).sized(14).foregroundStyle(.tone(palette.quiet)).whole()
        }
    }
}

struct Mark: View {
    var passed: Bool
    @Environment(\.palette) private var palette
    var body: some View {
        Image(systemName: passed ? "checkmark.circle.fill" : "xmark.octagon.fill").sized(22).foregroundStyle(.tone(passed ? palette.link : palette.danger))
            .accessibilityLabel(passed ? "Passed" : "Failed")
    }
}

/// AdministratorsRow leads to them, and says when there is only one.
struct AdministratorsRow: View {
    @ObservedObject var admins: AdministratorsModel
    @EnvironmentObject private var model: VaultModel

    var body: some View {
        let known = admins.administration.value
        VStack(alignment: .leading, spacing: 10) {
            if let known, known.admins.count == 1 { Notice(kind: .blocked, title: "Only one administrator", text: known.cautions?.first ?? "") }
            Button { model.open(.administrators) } label: {
                Row(symbol: "person.badge.key", title: "Administrators", detail: known.map { $0.admins.map(\.name.plain).joined(separator: ", ") } ?? "Who can change this vault") { Image(systemName: "chevron.right").accessibilityHidden(true) }
            }
            .buttonStyle(RowButton())
        }
        .padding(.vertical, 12)
    }
}

/// SharesScreen is what this device holds a part of.
struct SharesScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 0) {
                VStack(alignment: .leading, spacing: 8) {
                    Text(model.shares.value == nil ? "Secrets in this vault" : "Shares on this \(Wording.device)").heading()
                    if model.shares.value != nil {
                        Text("You hold one part of each secret. On its own, it opens nothing.").sized(16).foregroundStyle(.tone(palette.quiet)).whole()
                    }
                }
                .padding(20)
                if let shares = model.shares.value {
                    ForEach(shares) { secret($0) }
                    Rule()
                    Text("The filled square is your share, in your group’s blue panel.").sized(14).foregroundStyle(.tone(palette.quiet)).whole().padding(.horizontal, 20).padding(.vertical, 14)
                } else {
                    VStack(alignment: .leading, spacing: 16) {
                        LoadedView(loaded: model.overview, what: "Secrets are") { overview in
                            if overview.secrets.isEmpty { Text("There is no secret yet.").sized(16) }
                            ForEach(overview.secrets.sorted { $0.key < $1.key }, id: \.key) { name, version in
                                name_(name, version)
                                Rule()
                            }
                        }
                        LoadedView(loaded: model.shares, what: "Who holds the shares is") { _ in EmptyView() }
                    }
                    .padding(.horizontal, 20)
                }
            }
        } footer: { EmptyView() }
    }

    private func name_(_ name: String, _ version: Int) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(name.plain).sized(18, .bold).whole()
            Spacer()
            Text("Version \(version)").sized(14).foregroundStyle(.tone(palette.quiet))
        }
        .accessibilityElement(children: .combine)
    }

    private func secret(_ secret: SecretShares) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            Rule()
            VStack(alignment: .leading, spacing: 10) {
                name_(secret.secret, secret.version)
                SharePanels(groups: secret.groups)
                Text(secret.use).sized(14).foregroundStyle(.tone(palette.quiet)).whole()
            }
            .padding(.horizontal, 20).padding(.vertical, 14)
        }
    }
}

struct DevicesScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette
    @State private var isReporting = false
    @State private var suspended: String?
    @State private var problem: String?

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 0) {
                VStack(alignment: .leading, spacing: 8) {
                    Text("Your devices").heading()
                    if model.devices.value != nil {
                        Text("Both count as you. Approving on two devices is still one approval.").sized(16).foregroundStyle(.tone(palette.quiet)).whole()
                    }
                }
                .padding(20)
                if let devices = model.devices.value {
                    ForEach(devices) { device($0) }
                } else {
                    VStack(alignment: .leading, spacing: 14) {
                        Facts(facts: [.init("Identity", model.client.source)])
                        LoadedView(loaded: model.devices, what: "Your devices are") { _ in EmptyView() }
                    }
                    .padding(.horizontal, 20).padding(.bottom, 22)
                }
                if let admins = model.administrators { AdministratorsRow(admins: admins).padding(.horizontal, 20) }
                lost.padding(.horizontal, 20)
            }
            .padding(.bottom, 20)
        } footer: { EmptyView() }
        .sheet(isPresented: $isReporting) {
            ReasonSheet(title: "Suspend a lost device", explanation: "Its share stops working at once. Only an administrator can do this, and it is recorded for every organization.", action: "Suspend it", subject: "organization/device") { name, reason in
                await suspend(name, reason)
            }
        }
    }

    private func suspend(_ name: String, _ reason: String) async {
        (suspended, problem) = (nil, nil)
        do {
            try await model.client.suspend(name, reason: reason)
            suspended = name
        } catch {
            problem = message(error)
        }
    }

    private func device(_ device: Device) -> some View {
        HStack(spacing: 18) {
            Image(systemName: device.kind == .mac ? "laptopcomputer" : "iphone").resizable().scaledToFit().foregroundStyle(.tone(device.isThis ? palette.link : palette.quiet))
                .frame(width: 60, height: device.kind == .mac ? 46 : 72).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text(device.id.member.plain).sized(19, .bold).whole()
                Text(device.note).sized(15).foregroundStyle(.tone(device.isThis ? palette.panelQuiet : palette.quiet)).whole()
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 20).padding(.vertical, 22)
        .background(device.isThis ? palette.panel.color : .clear)
        .accessibilityElement(children: .combine)
    }

    private var lost: some View {
        VStack(alignment: .leading, spacing: 10) {
            Rule().padding(.bottom, 12)
            Text("Lost one?").sized(19, .bold).accessibilityAddTraits(.isHeader)
            Text("Ask any administrator to suspend it. Its share stops working at once, and the organizations then agree on a replacement.").sized(16).whole()
            if let suspended { Notice(kind: .unavailable, title: "\(suspended.plain) is suspended", text: "Every organization can see it. Now change the policy, and ask for the reshare operation.") }
            if let problem { Notice(kind: .failure, title: "telltale didn’t suspend it", text: problem) }
            Button("Report a lost device") { isReporting = true }.buttonStyle(WideButton(kind: .outlined, color: palette.danger))
            #if os(macOS)
            // An iPhone makes its keys before it gets here.
            Button("Add a device") { model.open(.enrol) }.buttonStyle(WideButton(kind: .quiet))
            #endif
        }
    }
}

/// EnrolScreen makes keys here, and shows what is left to do for this device.
struct EnrolScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette
    @State private var directory = "~/.config/telltale/keys"
    @State private var made: String?
    @State private var problem: String?
    @State private var isMaking = false

    var body: some View {
        Screen(ground: palette.hero) {
            VStack(alignment: .leading, spacing: 30) {
                VStack(alignment: .leading, spacing: 10) {
                    Text("Join \(model.enrolment.value.map { "\($0.organization)’s" } ?? "a") vault").heading(36)
                    Text("This \(Wording.device) will hold one share of each secret you help protect.").sized(17).foregroundStyle(.tone(palette.heroQuiet)).whole()
                }
                VStack(alignment: .leading, spacing: 0) {
                    let isDemo = model.enrolment.value != nil
                    Step(isDone: made != nil || isDemo, isLast: false, title: made != nil || isDemo ? "Keys made" : "Make keys", text: "One approves, one opens shares. Neither can leave the Secure Enclave.") {
                        if !isDemo { keys }
                    }
                    Step(isDone: isDemo, isLast: false, title: isDemo ? "Apple vouched for the app" : "Apple vouches for the app", text: isDemo ? "A genuine \(Wording.device), running the unmodified app." : "Not available yet.") { EmptyView() }
                    Step(isDone: false, isLast: true, title: "Administrators sign you in", text: isDemo ? "Read these words to them in person or on a call. They must see the same ones." : "") {
                        LoadedView(loaded: model.enrolment, what: "Comparing words is") { words($0) }
                    }
                }
            }
            .foregroundStyle(.tone(palette.heroInk)).padding(.horizontal, 24).padding(.top, 32).padding(.bottom, 20)
        } footer: {
            Button("Finish later") { model.back() }.buttonStyle(WideButton(kind: .quiet, color: palette.heroInk)).keyboardShortcut(.cancelAction)
        }
    }

    @ViewBuilder private var keys: some View {
        if let made {
            Text("Give these public halves to an administrator:").sized(15).whole()
            Text(made).sized(13).monospaced().whole().textSelection(.enabled).padding(12).background(RoundedRectangle(cornerRadius: 10).fill(.tone(palette.ringOpen)))
        } else {
            TextField("Folder for the keys", text: $directory).textFieldStyle(.roundedBorder).foregroundStyle(.primary).disabled(isMaking)
            Button(isMaking ? "Making keys" : "Make keys") { Task { await make() } }.buttonStyle(WideButton(kind: .onColor)).disabled(isMaking || directory.isEmpty)
        }
        if let problem { Text(problem).sized(15).foregroundStyle(.tone(palette.heroDanger)).whole().textSelection(.enabled) }
    }

    private func make() async {
        isMaking = true
        defer { isMaking = false }
        do {
            made = try await model.client.makeKeys(in: directory)
            problem = nil
        } catch {
            problem = message(error)
        }
    }

    private func words(_ enrolment: Enrolment) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            LazyVGrid(columns: [GridItem(.flexible(), alignment: .leading), GridItem(.flexible(), alignment: .leading)], alignment: .leading, spacing: 10) {
                ForEach(enrolment.words, id: \.self) { Text($0).sized(21, .bold) }
            }
            .foregroundStyle(.tone(Tone(0x131f3b))).padding(.horizontal, 18).padding(.vertical, 16).background(RoundedRectangle(cornerRadius: 14).fill(.white))
            Text("\(enrolment.signed) of \(enrolment.need) administrators has signed").sized(15, .semibold).whole()
        }
    }

    private struct Step<Content: View>: View {
        var isDone, isLast: Bool
        var title, text: String
        @ViewBuilder var content: () -> Content
        @Environment(\.palette) private var palette

        var body: some View {
            HStack(alignment: .top, spacing: 16) {
                VStack(spacing: 0) {
                    ZStack {
                        Circle().fill(isDone ? palette.ringDone.color : .clear)
                        if isDone { Image(systemName: "checkmark").font(.system(size: 14, weight: .heavy)).foregroundStyle(.tone(Tone(0x131f3b))) } else { Circle().strokeBorder(.white, lineWidth: 4) }
                    }
                    .frame(width: 28, height: 28).accessibilityElement().accessibilityLabel(isDone ? "Done" : "Not done")
                    if !isLast { Rectangle().fill(.tone(isDone ? palette.ringDone : palette.ringOpen)).frame(width: 4) }
                }
                VStack(alignment: .leading, spacing: 10) {
                    VStack(alignment: .leading, spacing: 3) {
                        Text(title).sized(18, .bold).whole()
                        if !text.isEmpty { Text(text).sized(15).foregroundStyle(.tone(palette.heroQuiet)).whole() }
                    }
                    content()
                }
                .frame(maxWidth: .infinity, alignment: .leading).padding(.bottom, isLast ? 0 : 26)
            }
            .fixedSize(horizontal: false, vertical: true)
        }
    }
}

/// SignInScreen confirms one's own sign-in, which needs nobody else.
struct SignInScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette
    @State private var isConfirming = false

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 22) {
                BackLink()
                LoadedView(loaded: model.signIn, what: "Your own sign-ins are") { wanted in
                    if let wanted { details(wanted) } else { Text("No sign-in is waiting.").sized(16) }
                }
                if let problem = model.signInProblem { Notice(kind: .failure, title: "It wasn’t confirmed", text: problem) }
            }
            .padding(.horizontal, 20).padding(.vertical, 8)
        } footer: {
            VStack(spacing: 8) {
                Button { Task { isConfirming = true; await model.confirmSignIn(); isConfirming = false } } label: {
                    Label(model.client.biometrics.map { "Confirm with \($0)" } ?? "Confirm", systemImage: model.client.biometrics == nil ? "signature" : "touchid")
                }
                .buttonStyle(WideButton(kind: .primary)).disabled(isConfirming || (model.signIn.value ?? nil) == nil)
                Button("This wasn’t me") { model.back() }.buttonStyle(WideButton(kind: .quiet, color: palette.danger))
            }
        }
    }

    private func details(_ wanted: SignIn) -> some View {
        VStack(alignment: .leading, spacing: 22) {
            Logo(service: wanted.service, size: 56)
            VStack(alignment: .leading, spacing: 8) {
                Text("Are you signing in to \(wanted.target)?").heading()
                Text("Only you need to confirm this one. Your team can see it in the record.").sized(16).foregroundStyle(.tone(palette.quiet)).whole()
            }
            Facts(facts: [.init("Cluster", wanted.target), .init("Can do", wanted.permits), .init("Asked on", wanted.device), .init("Reason", wanted.reason), .init("Lasts", "\(wanted.minutes) minutes, then it ends")])
            Text("Your Mac keeps the token in memory and adds it to each request. Your tools never see it.").sized(15).whole()
                .padding(.horizontal, 16).padding(.vertical, 14).frame(maxWidth: .infinity, alignment: .leading).background(RoundedRectangle(cornerRadius: 14).fill(.tone(palette.panel)))
        }
    }
}

/// SignedInScreen is how long one's sign-in still lasts.
struct SignedInScreen: View {
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette

    var body: some View {
        Screen(ground: palette.hero) {
            if let grant = model.grant {
                TimelineView(.periodic(from: .now, by: 1)) { _ in details(grant) }
                    .foregroundStyle(.tone(palette.heroInk)).padding(.horizontal, 24).padding(.top, 40).padding(.bottom, 20)
            }
        } footer: {
            VStack(spacing: 8) {
                Button("Done") { Task { model.home(); await model.reload() } }.buttonStyle(WideButton(kind: .onColor))
                Button("End access now") { Task { await model.endSignIn() } }.buttonStyle(WideButton(kind: .quiet, color: palette.heroDanger))
            }
        }
    }

    private func details(_ grant: SignInGrant) -> some View {
        let left = grant.left(at: model.now())
        return VStack(alignment: .leading, spacing: 22) {
            ZStack {
                Circle().stroke(.tone(palette.ringOpen).opacity(0.6), lineWidth: 26)
                Circle().trim(from: 0, to: left / max(1, grant.ends.timeIntervalSince(grant.confirmed))).stroke(.tone(palette.ringDone), lineWidth: 26).rotationEffect(.degrees(-90))
                VStack(spacing: 0) {
                    Text(Wording.clock(left)).font(.system(size: 52, weight: .heavy)).monospacedDigit()
                    Text("left").font(.system(size: 20)).foregroundStyle(.tone(palette.heroQuiet))
                }
            }
            .padding(13).frame(width: 232, height: 232).frame(maxWidth: .infinity)
            .accessibilityElement().accessibilityLabel("\(Wording.remaining(grant.ends, from: model.now())) left")
            VStack(alignment: .leading, spacing: 8) {
                Text(left > 0 ? "You’re signed in to \(grant.signIn.target)" : "Your sign-in has ended").heading(34)
                Text("Go back to your Mac. The command that was waiting has carried on.").sized(17).foregroundStyle(.tone(palette.heroQuiet)).whole()
            }
            VStack(spacing: 12) {
                fact("You confirmed", Wording.exact(grant.confirmed))
                fact("Token issued to your Mac", Wording.exact(grant.issued))
                fact("Ends", Wording.time(grant.ends))
            }
            if let problem = model.signInProblem { Text(problem).sized(15).foregroundStyle(.tone(palette.heroDanger)).whole() }
        }
    }

    private func fact(_ name: String, _ value: String) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(name).sized(16).foregroundStyle(.tone(palette.heroQuiet)).whole()
            Spacer()
            Text(value).sized(16, .bold).monospacedDigit()
        }
        .accessibilityElement(children: .combine)
    }
}
