import SwiftUI

/// CreateScreen goes from the page's code to a vault that this phone administers.
struct CreateScreen: View {
    @Binding var member: PhoneMember?
    var done: () -> Void

    private struct Claimed: Decodable { var hub, organization, environment: String }
    private struct Created: Decodable { var organization, environment, genesis, mark: String }

    @State private var claimed: Claimed?
    @State private var created: Created?
    @State private var person = ""
    @State private var name = ""
    @State private var understands = false
    @State private var needsCode = false
    @State private var isBusy = false
    @State private var isForgetting = false
    @State private var problem: String?

    var body: some View {
        NavigationStack {
            Form {
                if let created {
                    comparing(created)
                } else if let claimed, !needsCode {
                    reviewing(claimed)
                } else {
                    CodeField(hint: "Sign up at telltale-hub.flanksource.com and name your vault. The page then shows the code. It works for ten minutes.") { claim($0) }
                }
                if let problem { Section { Text(problem).foregroundStyle(.red).textSelection(.enabled) } }
                if created == nil { leaving }
            }
            .navigationTitle(created == nil ? "Create a vault" : "Your vault runs")
            .disabled(isBusy)
            .overlay { if isBusy { ProgressView().controlSize(.large) } }
        }
        .onAppear {
            guard claimed == nil, let member, let hub = member.hub else { return }
            claimed = Claimed(hub: hub, organization: member.organization, environment: member.environment ?? "")
            (person, name) = (member.person, member.name)
            // The vault is there, and nobody compared it yet. That needs no face.
            if member.hasJoined, let claimed { create(claimed) }
        }
        .confirmationDialog("Start over?", isPresented: $isForgetting, titleVisibility: .visible) {
            Button("Delete this iPhone’s keys", role: .destructive) { forget() }
        } message: { Text("If the vault runs already, nobody can manage it after that.") }
    }

    @ViewBuilder private func reviewing(_ claimed: Claimed) -> some View {
        Section {
            LabeledContent("Vault", value: claimed.organization)
            LabeledContent("At", value: URL(string: claimed.hub)?.host() ?? claimed.hub)
            if claimed.environment == "test" { LabeledContent("For", value: "Tests, not real secrets") }
        }
        Section {
            TextField("You, such as alice", text: $person)
            TextField("This iPhone, such as alice-iphone", text: $name, prompt: Text(person.isEmpty ? "This iPhone, such as alice-iphone" : suggested))
        } footer: { Text("Everybody in the vault sees these names.") }
        .textInputAutocapitalization(.never).autocorrectionDisabled().disabled(member != nil)
        Section {
            Text("**Telltale can’t open or use your secrets, or approve anything for you.** Your keys stay in this iPhone.")
            Text("**Telltale can read your vault’s record:** names, rules, requests and their reasons.")
        }
        Section {
            Toggle("I understand that I can lose this vault", isOn: $understands)
        } footer: {
            Text("You are the only administrator. If you lose this iPhone, or change its faces or fingers, before you add another one, nobody can manage this vault again, and we can’t recover it.")
        }
        Section {
            Button(member == nil ? "Create with \(PhoneKeys.biometrics)" : "Try again with \(PhoneKeys.biometrics)") { create(claimed) }.bold()
                .disabled(!understands || person.isEmpty)
        }
    }

    @ViewBuilder private func comparing(_ created: Created) -> some View {
        Section {
            Text(created.mark).font(.system(.largeTitle, weight: .heavy)).frame(maxWidth: .infinity).multilineTextAlignment(.center).accessibilityIdentifier("mark")
        } header: { Text("Does the page show the same?") } footer: { Text("If it does, press “Yes, that’s mine” there.") }
        Section { Button("It’s the same", action: confirm).bold() }
        Section {
            Button("It’s different", role: .destructive) { isForgetting = true }
        } footer: { Text("Somebody else then used the code. Say “No” on the page, which throws that vault away, and start over here.") }
    }

    private var leaving: some View {
        Section {
            if let member { Button(needsCode ? "Go on with \(member.organization)" : "Use a new code") { needsCode.toggle() } }
            if member == nil { Button("Back", action: back) } else { Button("Start over", role: .destructive) { isForgetting = true } }
        }
    }

    private var suggested: String { "\(person)-iphone" }

    private func claim(_ link: String) {
        run {
            try PhoneMember.prepareFolder()
            let next = try JSONDecoder().decode(Claimed.self, from: await Core.call(["op": "claim", "identity": member?.identity ?? PhoneMember.places, "link": link]))
            if let known = member, known.organization != next.organization || known.hub != next.hub {
                // Its keys were vouched for under the other name.
                try PhoneMember.forgetKeys()
                member = nil
            }
            (claimed, needsCode) = (next, false)
        }
    }

    private func create(_ claimed: Claimed) {
        run {
            if member == nil {
                member = try await PhoneMember.make(organization: claimed.organization, name: name.isEmpty ? suggested : name, person: person, hub: claimed.hub, environment: claimed.environment)
            }
            guard let member else { return }
            var request: [String: Any] = ["op": "create", "identity": member.identity, "enrol": try JSONSerialization.jsonObject(with: Data(contentsOf: member.request))]
            #if DEBUG && targetEnvironment(simulator)
            request["emulated"] = try PhoneMember.simulated()["emulated"]
            #endif
            created = try JSONDecoder().decode(Created.self, from: await Core.call(request, keys: member.keys, reason: "Create \(claimed.organization)", oneFace: true))
        }
    }

    private func confirm() {
        run {
            member?.isNew = nil
            try member?.save()
            done()
        }
    }

    /// A code that was claimed is of no use without keys, and would be in the way.
    private func back() {
        do {
            try PhoneMember.forget()
            done()
        } catch { problem = error.localizedDescription }
    }

    private func forget() {
        do {
            try PhoneMember.forget()
            (member, claimed, created, needsCode, problem) = (nil, nil, nil, false, nil)
        } catch { problem = error.localizedDescription }
    }

    private func run(_ work: @escaping () async throws -> Void) {
        (isBusy, problem) = (true, nil)
        Task {
            do { try await work() } catch { problem = error.localizedDescription }
            isBusy = false
        }
    }
}
