import SwiftUI
import VaultUI

@main
struct TelltaleVaultApp: App {
    var body: some Scene {
        WindowGroup { Start() }
    }
}

/// Start is the vault of this phone, or what is left to do to have one.
struct Start: View {
    private enum Stage {
        case setup, creating, administering, leaving, failed(String)
        /// The keys can't be used again, and why.
        case ended(String)
        case vault(VaultModel)
    }

    @State private var stage: Stage?
    @State private var member: PhoneMember?

    var body: some View {
        switch stage {
        case nil: Color.clear.onAppear(perform: begin)
        case .setup:
            SetupScreen(member: $member, joined: begin, create: { stage = .creating }, administer: { stage = .administering }) { stage = .vault(VaultModel(client: DemoVault())) }
        case .creating: CreateScreen(member: $member, done: begin)
        case .administering:
            AdministerScreen(member: $member, done: begin) { member?.hasJoined == true ? open() : begin() }
        case .vault(let model): VaultRoot(model: model)
        case .leaving:
            VStack(spacing: 16) {
                Text("Leave this vault?").font(.headline)
                Text("This deletes the keys of this iPhone for good. Somebody has to invite or enrol it again.").font(.footnote)
                if member?.administrator != nil {
                    Text("This iPhone administers the vault, or did. If nobody else does, nobody can manage that vault again.").font(.footnote).bold()
                }
                Button("Delete the keys and start again", role: .destructive) {
                    do {
                        try PhoneMember.forget()
                        begin()
                    } catch { stage = .failed(error.localizedDescription) }
                }
                Button("Back", action: open)
            }
            .padding()
        case .ended(let why):
            VStack(spacing: 16) {
                Text("This iPhone has to join again").font(.headline)
                Text(why).font(.footnote).textSelection(.enabled)
                Text("An administrator has to enrol its new keys, and should suspend the old ones.").font(.footnote)
                if member?.administrator != nil {
                    Text("This iPhone administered the vault too. If nobody else does, nobody can manage that vault again.").font(.footnote).bold()
                }
                Button("Delete the old keys and start again", role: .destructive) {
                    do {
                        try PhoneMember.forget()
                        begin()
                    } catch { stage = .failed(error.localizedDescription) }
                }
            }
            .padding()
        case .failed(let why):
            VStack(spacing: 16) {
                Text("This iPhone’s keys can’t be read").font(.headline)
                Text(why).font(.footnote).textSelection(.enabled)
                Button("Try again", action: begin)
            }
            .padding()
        }
    }

    private func open() {
        guard let member else { return }
        stage = .vault(VaultModel(client: PhoneVault(member: member) { stage = .ended(KeysEnded().localizedDescription) }, becomeAdministrator: { stage = .administering }, startOver: { stage = .leaving }))
    }

    private func begin() {
        do {
            member = try PhoneMember.load()
            if member != nil, PhoneMember.isJoining || member?.joining != nil || member?.name.isEmpty == true && member?.hasJoined == false {
                stage = .administering
            } else if member?.isNew == true {
                stage = .creating
            } else if member?.hasJoined == true {
                open()
            } else {
                stage = .setup
            }
        } catch let error as KeysOutdated {
            stage = .ended(error.localizedDescription)
        } catch { stage = .failed(error.localizedDescription) }
    }
}
