import CoreImage.CIFilterBuiltins
import SwiftUI

/// AdministratorsScreen is who signs for the organization. It adds and removes them.
struct AdministratorsScreen: View {
    @ObservedObject var admins: AdministratorsModel
    @EnvironmentObject private var model: VaultModel
    @Environment(\.palette) private var palette
    @State private var isAdding = false
    @State private var removing: Administration.Admin?

    var body: some View {
        Screen {
            VStack(alignment: .leading, spacing: 18) {
                if admins.step == .list {
                    BackLink(title: "Back to devices")
                } else if !isWorking {
                    Button(isInviting ? "Stop the invite" : "Back to administrators") { admins.close() }.buttonStyle(TextLink()).keyboardShortcut(.cancelAction)
                }
                if let problem = admins.problem { Notice(kind: .failure, title: "That did not finish", text: problem) }
                step
            }
            .padding(20)
        } footer: { EmptyView() }
        .task { await admins.reload() }
        .onDisappear { admins.close() }
        .sheet(isPresented: $isAdding) { AddSheet { name, person in Task { await admins.invite(name: name, person: person) } } }
        .sheet(item: $removing) { admin in
            ReasonSheet(title: "Remove \(admin.name.plain)", explanation: "What they signed and was recorded still counts. What nobody recorded yet doesn’t any more. Their devices stay enrolled until you suspend them.", action: "Review the change") { _, reason in
                await admins.review(.init(remove: admin.name, reason: reason))
            }
        }
    }

    private var isInviting: Bool { if case .inviting = admins.step { return true } else { return false } }
    private var isWorking: Bool { if case .working = admins.step { return true } else { return false } }

    @ViewBuilder private var step: some View {
        switch admins.step {
        case .list: list
        case .working(let what): ProgressView(what).frame(maxWidth: .infinity, minHeight: 200)
        case .inviting(let words, let name): InviteView(words: words, name: name)
        case .joined(let newcomer): joined(newcomer)
        case .review(let change, let review): self.review(change, review)
        case .waiting(let changes): waiting(changes)
        case .done(let result): done(result)
        }
    }

    @ViewBuilder private var list: some View {
        Text("Administrators").heading()
        LoadedView(loaded: admins.administration, what: "Administrators are") { administration in
            Text(administration.need == 1 ? "One of them has to sign a change." : "\(administration.need) people have to sign a change.").sized(16).foregroundStyle(.tone(palette.quiet)).whole()
            ForEach(administration.cautions ?? [], id: \.self) { Notice(kind: .blocked, title: administration.admins.count == 1 ? "Only one administrator" : "Watch out", text: $0) }
            VStack(spacing: 0) {
                ForEach(administration.admins) { admin in
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(admin.name.plain).sized(18, .bold).whole()
                            Text(admin.me == true ? "This \(Wording.device)" : admin.person == admin.name ? "Administrator" : "A key of \(admin.person.plain)").sized(14).foregroundStyle(.tone(palette.quiet)).whole()
                        }
                        .accessibilityElement(children: .combine)
                        Spacer()
                        if administration.me != nil, admin.me != true {
                            Button("Remove") { removing = admin }.buttonStyle(TextLink(color: palette.danger)).accessibilityLabel("Remove \(admin.name.plain)")
                        }
                    }
                    .padding(.vertical, 10)
                    Rule()
                }
            }
            if administration.me != nil {
                actions(administration)
            } else if let become = model.becomeAdministrator {
                Button("Administer with this \(Wording.device)", action: become).buttonStyle(WideButton(kind: .outlined))
            }
        }
    }

    @ViewBuilder private func actions(_ administration: Administration) -> some View {
        Button("Add an administrator") { isAdding = true }.buttonStyle(WideButton(kind: .primary))
        Button("Look for changes to sign") { Task { await admins.look() } }.buttonStyle(WideButton(kind: .outlined))
        if administration.people > 1 {
            Menu("How many have to sign") {
                ForEach(Array(1...administration.people), id: \.self) { need in
                    Button("\(need) of \(administration.people)") { Task { await admins.review(.init(need: need)) } }.disabled(need == administration.need)
                }
            }
            .sized(16, .semibold).frame(minHeight: 44)
            if administration.people > 2, administration.need == 1 {
                Text("With \(administration.people) people, two are safer: nobody can then change the vault with one stolen device.").sized(14).foregroundStyle(.tone(palette.quiet)).whole()
            }
        }
    }

    @ViewBuilder private func joined(_ newcomer: NewAdministrator) -> some View {
        Text("Did \(newcomer.person.plain) just join?").heading()
        Text("Ask them whether their device says so. Whoever had the words could join in their place.").sized(16).whole()
        Button("Yes, that was \(newcomer.person.plain)") { Task { await admins.review(.init(add: newcomer)) } }.buttonStyle(WideButton(kind: .primary))
        Button("No, stop") { admins.close() }.buttonStyle(WideButton(kind: .outlined, color: palette.danger))
    }

    @ViewBuilder private func review(_ change: AdministratorChange, _ review: ChangeReview) -> some View {
        Text("What this changes").heading()
        sentences(review.changes, review.cautions)
        if let reason = change.reason, !reason.isEmpty { Facts(facts: [.init("Reason", reason.plain)]) }
        Button("Sign with \(model.client.biometrics ?? "your key")") { Task { await admins.sign() } }.buttonStyle(WideButton(kind: .primary))
    }

    @ViewBuilder private func sentences(_ changes: [String]?, _ cautions: [String]?) -> some View {
        ForEach(changes ?? [], id: \.self) { Text($0.plain).sized(18, .semibold).whole() }
        ForEach(cautions ?? [], id: \.self) { Notice(kind: .blocked, title: "After that", text: $0.plain) }
    }

    @ViewBuilder private func waiting(_ changes: [WaitingChange]) -> some View {
        Text("Changes to sign").heading()
        if changes.isEmpty { Text("Nothing waits for a signature.").sized(16) }
        ForEach(changes) { change in
            VStack(alignment: .leading, spacing: 10) {
                if (change.changes ?? []).isEmpty { Text("\(change.kind.plain): \((change.about ?? "").plain)").sized(18, .semibold).whole() }
                sentences(change.changes, change.cautions)
                Facts(facts: [
                    .init("Signed by", (change.signed ?? []).isEmpty ? "Nobody whose signature holds" : (change.signed ?? []).map(\.plain).joined(separator: ", ")),
                ] + (change.reason.map { [.init("Reason", $0.plain)] } ?? []) + (change.waits.map { [.init("Waits", $0.plain)] } ?? []))
                if change.canSign {
                    Button("Sign with \(model.client.biometrics ?? "your key")") { Task { await admins.sign(change) } }.buttonStyle(WideButton(kind: .primary))
                } else {
                    Text("This \(Wording.device) can’t show all of it, or it doesn’t hold. Look at it with telltale vault sign.").sized(14).foregroundStyle(.tone(palette.quiet)).whole()
                }
                Rule()
            }
        }
    }

    @ViewBuilder private func done(_ result: ChangeResult) -> some View {
        Text(result.waits == nil ? "The change counts now" : "Your signature is there").heading()
        Text(result.waits.map { "The others are told. \($0.plain)." } ?? "Every organization can see it.").sized(16).whole()
        sentences(nil, result.cautions)
        Button("Done") { admins.close() }.buttonStyle(WideButton(kind: .primary))
    }
}

/// InviteView has the words to say, and the same as a QR code.
private struct InviteView: View {
    var words: InviteWords
    var name: String
    @Environment(\.palette) private var palette

    var body: some View {
        Text("Read these to \(name.plain)").heading()
        VStack(alignment: .leading, spacing: 4) {
            ForEach(words.words.split(separator: " ").map(String.init), id: \.self) { Text($0).sized(34, .heavy).textSelection(.enabled) }
        }
        .accessibilityElement(children: .combine)
        if let code {
            Image(decorative: code, scale: 1).interpolation(.none).resizable().scaledToFit().frame(width: 220, height: 220).padding(12).background(.white)
                .accessibilityElement().accessibilityLabel("The same as a code to scan")
        }
        Text("In their app, they choose “Administer a vault”, and type the organization and these words, or scan the code. If their iPhone has this vault already, that is under Devices, Administrators. Tell nobody else.").sized(16).whole()
        ProgressView("Waiting for them, for ten minutes").frame(maxWidth: .infinity)
            #if os(iOS)
            // A phone that locks itself ends the invite.
            .onAppear { UIApplication.shared.isIdleTimerDisabled = true }
            .onDisappear { UIApplication.shared.isIdleTimerDisabled = false }
            #endif
    }

    private var code: CGImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(words.link.utf8)
        guard let image = filter.outputImage else { return nil }
        return CIContext().createCGImage(image, from: image.extent)
    }
}

/// AddSheet asks who is invited.
private struct AddSheet: View {
    var run: (String, String) -> Void
    @State private var person = ""
    @State private var name = ""
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Add an administrator").heading(24)
            Text("They can then change who else administers the vault, and what its rules are.").sized(16).whole()
            TextField("Who, such as bob", text: $person).textFieldStyle(.roundedBorder).sized(16)
            TextField("Name of their key, if they have several", text: $name).textFieldStyle(.roundedBorder).sized(16)
            Button("Make three words") {
                dismiss()
                run(trimmed(name).isEmpty ? trimmed(person) : trimmed(name), trimmed(person))
            }
            .buttonStyle(WideButton(kind: .primary)).disabled(trimmed(person).isEmpty)
            Button("Cancel") { dismiss() }.buttonStyle(WideButton(kind: .quiet)).keyboardShortcut(.cancelAction)
        }
        #if os(iOS)
        .textInputAutocapitalization(.never)
        #endif
        .autocorrectionDisabled()
        .padding(20).frame(minWidth: 340, idealWidth: 380).modifier(Themed())
    }

    private func trimmed(_ text: String) -> String { text.trimmingCharacters(in: .whitespaces) }
}
