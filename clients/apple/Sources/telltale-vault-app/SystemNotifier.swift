import UserNotifications
import VaultUI

/// SystemNotifier shows requests in Notification Center. A notification only opens the
/// request: it has no button that answers it.
@MainActor
final class SystemNotifier: NSObject, Notifier, UNUserNotificationCenterDelegate {
    private nonisolated static let start = "request ", category = "request"
    private let center = UNUserNotificationCenter.current()
    var open: (String) -> Void = { _ in }

    override init() {
        super.init()
        center.delegate = self
        // macOS shows this in place of the text while it hides previews, as on a locked screen.
        center.setNotificationCategories([UNNotificationCategory(identifier: Self.category, actions: [], intentIdentifiers: [], hiddenPreviewsBodyPlaceholder: RequestNote.hidden)])
    }

    func ask() async {
        guard await center.notificationSettings().authorizationStatus == .notDetermined else { return }
        // Their answer is in the settings, which are read each time.
        _ = try? await center.requestAuthorization(options: [.alert, .sound])
    }

    func isRefused() async -> Bool { await center.notificationSettings().authorizationStatus == .denied }

    func show(_ note: RequestNote) async -> Bool {
        guard await center.notificationSettings().authorizationStatus == .authorized else { return false }
        let content = UNMutableNotificationContent()
        (content.title, content.body, content.sound, content.categoryIdentifier) = (note.title, note.body, .default, Self.category)
        do {
            try await center.add(UNNotificationRequest(identifier: Self.start + note.id, content: content, trigger: nil))
            return true
        } catch {
            NSLog("a notification was not shown: %@", error.localizedDescription)
            return false
        }
    }

    func withdraw(_ ids: [String]) {
        center.removeDeliveredNotifications(withIdentifiers: ids.map { Self.start + $0 })
    }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions { [.banner, .list, .sound] }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let name = response.notification.request.identifier
        guard response.actionIdentifier == UNNotificationDefaultActionIdentifier, name.hasPrefix(Self.start) else { return }
        await MainActor.run { open(String(name.dropFirst(Self.start.count))) }
    }
}
