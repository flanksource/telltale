import Foundation
import ServiceManagement
import VaultUI

/// LoginItem has macOS open the app when its owner logs in. macOS keeps the setting, also
/// for the choice in the installer, so there is only one.
@MainActor
enum LoginItem {
    static var settings: MenuSettings {
        switch SMAppService.mainApp.status {
        case .enabled: return MenuSettings(opensAtLogin: true)
        case .requiresApproval: return MenuSettings(opensAtLogin: false, loginProblem: "macOS does not allow it yet. Turn it on in System Settings › General › Login Items.")
        default: return MenuSettings(opensAtLogin: false)
        }
    }

    /// Gives what went wrong.
    static func set(_ opens: Bool) -> String? {
        do {
            if opens { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
            return nil
        } catch {
            return "macOS did not change it: \(error.localizedDescription)"
        }
    }

    /// Whether macOS started the app because somebody logged in. It is only known while
    /// the app starts.
    static var startedApp: Bool {
        guard let event = NSAppleEventManager.shared().currentAppleEvent, event.eventID == kAEOpenApplication else { return false }
        return event.paramDescriptor(forKeyword: keyAEPropData)?.enumCodeValue == keyAELaunchedAsLogInItem
    }
}
