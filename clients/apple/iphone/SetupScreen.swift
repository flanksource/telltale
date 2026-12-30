import SwiftUI
import UniformTypeIdentifiers

/// SetupScreen makes the phone's keys, and joins once administrators enrolled it.
struct SetupScreen: View {
    @Binding var member: PhoneMember?
    var joined: () -> Void
    var create: () -> Void
    var administer: () -> Void
    var lookAround: () -> Void

    @State private var isJoining = false
    @State private var organization = ""
    @State private var name = ""
    @State private var person = ""
    @State private var network: URL?
    @State private var signed: URL?
    @State private var picking: Pick?
    @State private var isPicking = false
    @State private var isBusy = false
    @State private var isForgetting = false
    @State private var problem: String?

    private enum Pick { case network, signed }

    var body: some View {
        NavigationStack {
            Form {
                if let member { enrolling(member) } else if isJoining { naming } else { choosing }
                if let problem {
                    Section { Text(problem).foregroundStyle(.red).textSelection(.enabled) }
                }
                Section {
                    Button("Look around with sample data", action: lookAround)
                    if let policy = URL(string: "https://flanksource.com/privacy") { Link("Privacy policy", destination: policy) }
                }
            }
            .navigationTitle(member == nil && !isJoining ? "Telltale vault" : "Join a vault")
            .disabled(isBusy)
            .overlay { if isBusy { ProgressView().controlSize(.large) } }
        }
        .fileImporter(isPresented: $isPicking, allowedContentTypes: [.json, .yaml, .data]) { result in
            do {
                let url = try result.get()
                if picking == .network { network = url } else { signed = url }
            } catch { problem = error.localizedDescription }
        }
    }

    @ViewBuilder private var choosing: some View {
        Section {
            Button("Create a vault", action: create)
        } footer: { Text("Sign up at telltale-hub.flanksource.com first. The page shows a code for this iPhone.") }
        Section {
            Button("Join with this iPhone") { isJoining = true }
        } footer: { Text("To approve requests, in a vault that your organization has already.") }
        Section {
            Button("Administer a vault", action: administer)
        } footer: { Text("With three words that one of its administrators tells you.") }
    }

    @ViewBuilder private var naming: some View {
        Section { Button("Back") { isJoining = false } }
        Section {
            field("Organization, such as acme", $organization)
            field("This iPhone, such as alice-iphone", $name)
            field("You, such as alice", $person)
        } footer: {
            Text("Ask an administrator for these. All of your devices have the same person, and count as one approval.")
        }
        Section {
            Button("Make keys") {
                run { member = try await PhoneMember.make(organization: organization, name: name, person: person) }
            }
            .disabled([organization, name, person].contains(""))
        } footer: {
            Text("The keys can’t leave this iPhone. \(PhoneKeys.biometrics) is needed once to read for an hour, and once each time that you approve or refuse. Setting up another face or finger ends the keys, and this iPhone then has to join again.")
        }
    }

    @ViewBuilder private func enrolling(_ member: PhoneMember) -> some View {
        Section("1. Send your public keys") {
            ShareLink("Send \(member.request.lastPathComponent)", item: member.request)
            Text("An administrator runs telltale vault enrol, and enough of them sign it.").font(.footnote).foregroundStyle(.secondary)
        }
        Section("2. Add what they send back") {
            picker("network.yaml", network) { pick(.network) }
            picker("signed.json", signed) { pick(.signed) }
            Text("Take network.yaml only from an administrator you trust. It says whose ledgers this iPhone believes.").font(.footnote).foregroundStyle(.secondary)
            Button("Join") {
                run {
                    guard let network, let signed else { return }
                    try await member.join(network: network, signed: signed)
                    joined()
                }
            }
            .disabled(network == nil || signed == nil)
        }
        Section {
            Button("Start again", role: .destructive) { isForgetting = true }
                .confirmationDialog("Delete this iPhone’s keys?", isPresented: $isForgetting, titleVisibility: .visible) {
                    Button("Delete keys", role: .destructive) {
                        run {
                            try PhoneMember.forget()
                            (self.member, network, signed) = (nil, nil, nil)
                        }
                    }
                } message: { Text("If administrators signed these keys already, they have to enrol this iPhone again.") }
        }
    }

    private func field(_ title: String, _ text: Binding<String>) -> some View {
        TextField(title, text: text).textInputAutocapitalization(.never).autocorrectionDisabled()
    }

    private func picker(_ title: String, _ url: URL?, _ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack {
                Text("Add \(title)")
                Spacer()
                if url != nil { Image(systemName: "checkmark.circle.fill").foregroundStyle(.green).accessibilityLabel("Added") }
            }
        }
    }

    private func pick(_ what: Pick) {
        #if DEBUG && targetEnvironment(simulator)
        // The tests can't use the file picker.
        if let folder = ProcessInfo.processInfo.environment["TELLTALE_TEST_FILES"].map(URL.init(fileURLWithPath:)) {
            if what == .network { network = folder.appendingPathComponent("network.yaml") } else { signed = folder.appendingPathComponent("signed.json") }
            return
        }
        #endif
        (picking, isPicking) = (what, true)
    }

    private func run(_ work: @escaping () async throws -> Void) {
        (isBusy, problem) = (true, nil)
        Task {
            do { try await work() } catch { problem = error.localizedDescription }
            isBusy = false
        }
    }
}
