import Foundation

/// LoginWish is what somebody chose in the installer, which can't change their login items.
/// The app does that when it next starts, once. From then on only its own setting counts.
public enum LoginWish {
    /// clients/apple/release/pkg/login/postinstall writes it.
    static let key = "InstallerAskedToOpenAtLogin"

    public static func take(from store: UserDefaults) -> Bool {
        let wished = store.bool(forKey: key)
        store.removeObject(forKey: key)
        return wished
    }
}
