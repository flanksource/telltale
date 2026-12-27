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
        case setup, failed(String)
        case vault(VaultModel)
    }

    @State private var stage: Stage?
    @State private var member: PhoneMember?

    var body: some View {
        switch stage {
        case nil: Color.clear.onAppear(perform: begin)
        case .setup: SetupScreen(member: $member, joined: begin) { stage = .vault(VaultModel(client: DemoVault())) }
        case .vault(let model): VaultRoot(model: model)
        case .failed(let why):
            VStack(spacing: 16) {
                Text("This iPhone’s keys can’t be read").font(.headline)
                Text(why).font(.footnote).textSelection(.enabled)
                Button("Try again", action: begin)
            }
            .padding()
        }
    }

    private func begin() {
        do {
            member = try PhoneMember.load()
            if let member, PhoneMember.hasJoined {
                stage = .vault(VaultModel(client: PhoneVault(member: member)))
            } else {
                stage = .setup
            }
        } catch { stage = .failed(error.localizedDescription) }
    }
}
