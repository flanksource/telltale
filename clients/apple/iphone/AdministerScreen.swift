import SwiftUI

/// AdministerScreen is for somebody who was invited to administer a vault. It waits
/// until the others signed.
struct AdministerScreen: View {
    @Binding var member: PhoneMember?
    var done: () -> Void
    /// Goes on without it, such as to the vault that this phone has as a device.
    var leave: () -> Void

    private struct Progress: Decodable {
        var administrator, person, hub, environment: String
        var has, need: Int
        var joined: Bool
        var met: PhoneMember.Met { .init(administrator: administrator, person: person, hub: hub, environment: environment) }
    }

    @State private var hub = "https://telltale-hub.flanksource.com"
    @State private var organization = ""
    @State private var words = ""
    @State private var progress: Progress?
    @State private var isWaiting = false
    @State private var isBusy = false
    @State private var meeting: Task<Void, Never>?
    @State private var isStopping = false
    @State private var problem: String?

    var body: some View {
        NavigationStack {
            Form {
                if isWaiting { waiting } else { asking }
                if let problem { Section { Text(problem).foregroundStyle(.red).textSelection(.enabled) } }
                if !isWaiting || member?.hasJoined == true { Section { Button(isWaiting ? "Use the vault meanwhile" : "Back", action: leave) } }
            }
            .navigationTitle("Administer a vault")
            .disabled(isBusy)
            .overlay { if isBusy { ProgressView().controlSize(.large) } }
            .toolbar { if let meeting { Button("Stop") { meeting.cancel() } } }
        }
        .onAppear {
            organization = member?.organization ?? ""
            // An answer that got lost is in the core's files.
            isWaiting = member?.joining != nil || member?.name.isEmpty == true || PhoneMember.isJoining
        }
        .confirmationDialog("Stop waiting?", isPresented: $isStopping, titleVisibility: .visible) {
            Button("Stop waiting", role: .destructive, action: stop)
        } message: { Text("Tell the administrator first. If they still sign, the vault has an administrator without a key.") }
        .task(id: isWaiting) { while isWaiting, !Task.isCancelled { await look() } }
    }

    @ViewBuilder private var asking: some View {
        Section {
            TextField("Organization, such as acme", text: $organization)
            TextField("Three words", text: $words)
            TextField("Hub", text: $hub).keyboardType(.URL)
            Button("Join with the words") { meet(["hub": hub, "organization": organization, "words": words]) }.disabled(organization.isEmpty || words.split(separator: " ").count != 3)
        } footer: { Text("An administrator reads the words to you. They work once, for ten minutes.") }
        .textInputAutocapitalization(.never).autocorrectionDisabled()
        CodeField(hint: "The code is on the administrator’s screen.") { meet(["link": $0]) }
    }

    @ViewBuilder private var waiting: some View {
        Section {
            if let met = member?.joining {
                LabeledContent("You", value: met.administrator)
                LabeledContent("At", value: URL(string: met.hub)?.host() ?? met.hub)
            }
            HStack {
                ProgressView()
                Text(progress.map { "\($0.has) of \($0.need) signed" } ?? "Asking")
            }
        } footer: { Text("Tell the administrator that it was you who joined. This iPhone goes on by itself once they signed.") }
        Section { Button("Stop waiting", role: .destructive) { isStopping = true } }
    }

    private func meet(_ by: [String: Any]) {
        (isBusy, problem) = (true, nil)
        // A phone that locks itself ends this.
        UIApplication.shared.isIdleTimerDisabled = true
        meeting = Task {
            let before = member
            do {
                try PhoneMember.prepareFolder()
                var next = try before ?? PhoneMember(organization: "", name: "", person: "", keys: .make())
                next.keys = try next.keys.administering()
                // The keys are kept before anybody hears of them.
                try next.save()
                member = next
                next.joining = try JSONDecoder().decode(PhoneMember.Met.self, from: await Core.call(["op": "meet", "identity": next.identity].merging(by) { $1 }, keys: next.keys, reason: "Agree to administer a vault"))
                try next.save()
                (member, isWaiting) = (next, true)
            } catch {
                problem = error.localizedDescription
                // The other side can have the answer though this one didn't hear so.
                if PhoneMember.isJoining { isWaiting = true } else { restore(before) }
            }
            (isBusy, meeting) = (false, nil)
            UIApplication.shared.isIdleTimerDisabled = false
        }
    }

    private func restore(_ before: PhoneMember?) {
        do {
            if let before { try before.save() } else { try PhoneMember.forgetKeys() }
            member = before
        } catch { problem = error.localizedDescription }
    }

    private func look() async {
        guard var next = member else { return }
        do {
            guard PhoneMember.isJoining else {
                // Nobody ever heard of these keys.
                next.joining = nil
                if next.name.isEmpty { try PhoneMember.forget() } else { try next.save() }
                (member, isWaiting) = (next.name.isEmpty ? nil : next, false)
                return
            }
            let now = try JSONDecoder().decode(Progress.self, from: await Core.call(["op": "joined", "identity": next.identity]))
            guard !Task.isCancelled else { return }
            (progress, problem) = (now, nil)
            if now.joined { return try await finish(now.met) }
            if next.joining == nil {
                next.joining = now.met
                try next.save()
                member = next
            }
        } catch { if !Task.isCancelled { problem = error.localizedDescription } }
        try? await Task.sleep(for: .seconds(3))
    }

    /// The core keeps its answer until this phone has saved who it is.
    private func finish(_ met: PhoneMember.Met) async throws {
        guard var next = member else { return }
        (next.administrator, next.hub, next.joining) = (met.administrator, met.hub, nil)
        if next.name.isEmpty { (next.organization, next.person) = (String(met.administrator.prefix { $0 != "/" }), met.person) }
        try next.save()
        member = next
        _ = try await Core.call(["op": "unjoin", "identity": next.identity])
        isWaiting = false
        done()
    }

    private func stop() {
        guard var next = member else { return }
        (isBusy, isWaiting) = (true, false)
        Task {
            do {
                _ = try await Core.call(["op": "unjoin", "identity": next.identity])
                next.joining = nil
                if next.name.isEmpty { try PhoneMember.forget() } else { try next.save() }
                member = next.name.isEmpty ? nil : next
                leave()
            } catch { problem = error.localizedDescription }
            isBusy = false
        }
    }
}
