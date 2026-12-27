import CryptoKit
import Foundation
import LocalAuthentication

struct Problem: LocalizedError {
    var errorDescription: String?
    init(_ text: String) { errorDescription = text }
}

/// PhoneKeys are two P-256 keys in this phone's Secure Enclave. What is stored
/// is encrypted by it, and of no use on another phone.
struct PhoneKeys: Codable {
    /// signs what the phone states and reads. It needs an unlocked phone, and no
    /// face: one approval uses it many times.
    let sign: Data
    /// share opens the phone's share. Every use needs the face or finger that was
    /// enrolled when the key was made.
    let share: Data
    let signPoint: Data
    let sharePoint: Data

    static func make() throws -> PhoneKeys {
        guard SecureEnclave.isAvailable else { throw Problem("This iPhone has no Secure Enclave.") }
        guard LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil) else {
            throw Problem("Set up Face ID or Touch ID on this iPhone first. Each approval needs it.")
        }
        let sign = try SecureEnclave.P256.Signing.PrivateKey(accessControl: access([.privateKeyUsage]))
        #if targetEnvironment(simulator)
        // A simulator can't make a key that needs a face. See secret(with:reason:).
        let rules: SecAccessControlCreateFlags = [.privateKeyUsage]
        #else
        let rules: SecAccessControlCreateFlags = [.privateKeyUsage, .biometryCurrentSet]
        #endif
        let share = try SecureEnclave.P256.KeyAgreement.PrivateKey(accessControl: access(rules))
        return PhoneKeys(sign: sign.dataRepresentation, share: share.dataRepresentation,
                         signPoint: sign.publicKey.x963Representation, sharePoint: share.publicKey.x963Representation)
    }

    private static func access(_ flags: SecAccessControlCreateFlags) throws -> SecAccessControl {
        var error: Unmanaged<CFError>?
        guard let control = SecAccessControlCreateWithFlags(nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly, flags, &error) else {
            throw error?.takeRetainedValue() ?? Problem("The Secure Enclave refused the key’s rules.")
        }
        return control
    }

    /// Given is a digest that Go computed.
    private struct Given: Digest {
        static let byteCount = 32
        let bytes: [UInt8]
        func withUnsafeBytes<R>(_ body: (UnsafeRawBufferPointer) throws -> R) rethrows -> R { try bytes.withUnsafeBytes(body) }
        func makeIterator() -> Array<UInt8>.Iterator { bytes.makeIterator() }
        var description: String { "a SHA-256 digest" }
    }

    func signature(of digest: Data) throws -> Data {
        guard digest.count == Given.byteCount else { throw Problem("The digest has \(digest.count) bytes.") }
        return try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: sign).signature(for: Given(bytes: [UInt8](digest))).derRepresentation
    }

    /// Asks for a face, and shows reason with it where the phone has Touch ID.
    func secret(with peer: Data, reason: String) throws -> Data {
        let context = LAContext()
        context.localizedReason = reason
        #if targetEnvironment(simulator)
        let shown = DispatchSemaphore(value: 0)
        var refusal: Error?
        context.evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, localizedReason: reason) { matches, error in
            if !matches { refusal = error ?? Problem("That face is not yours.") }
            shown.signal()
        }
        shown.wait()
        if let refusal { throw refusal }
        #endif
        let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(dataRepresentation: share, authenticationContext: context)
        return try key.sharedSecretFromKeyAgreement(with: P256.KeyAgreement.PublicKey(x963Representation: peer)).withUnsafeBytes { Data($0) }
    }

    static var biometrics: String {
        let context = LAContext()
        _ = context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil)
        return context.biometryType == .touchID ? "Touch ID" : "Face ID"
    }
}
