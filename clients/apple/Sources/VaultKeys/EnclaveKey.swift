// VaultKeys makes and uses P-256 keys in the Secure Enclave of a Mac or an
// iPhone. What it gives to store is encrypted by the Secure Enclave, and of no
// use on another device.
import CryptoKit
import Foundation
import LocalAuthentication

public struct KeyFailure: Error, CustomStringConvertible {
    public var description: String
    public init(_ description: String) { self.description = description }
}

/// Access is when a key can be used.
public enum Access: String, Codable, Sendable {
    /// Each use needs the finger or face that was enrolled when the key was made.
    case person
    /// The device has to be unlocked.
    case unlocked
    /// Somebody has to have unlocked the device once since it started. This is for
    /// a service that runs while nobody is there.
    case service

    func control() throws -> SecAccessControl {
        let when = self == .service ? kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly : kSecAttrAccessibleWhenUnlockedThisDeviceOnly
        let flags: SecAccessControlCreateFlags = self == .person ? [.privateKeyUsage, .biometryCurrentSet] : [.privateKeyUsage]
        var error: Unmanaged<CFError>?
        guard let control = SecAccessControlCreateWithFlags(nil, when, flags, &error) else {
            throw KeyFailure("access control: \(String(describing: error?.takeRetainedValue()))")
        }
        return control
    }
}

/// EnclaveKey is what to store of a key, and its public half as an uncompressed
/// point.
public struct EnclaveKey: Codable, Equatable, Sendable {
    public var stored: Data
    public var point: Data

    public init(stored: Data, point: Data) { (self.stored, self.point) = (stored, point) }

    /// Makes a key that signs.
    public static func signing(_ access: Access) throws -> EnclaveKey {
        try available()
        let key = try SecureEnclave.P256.Signing.PrivateKey(accessControl: access.control())
        return EnclaveKey(stored: key.dataRepresentation, point: key.publicKey.x963Representation)
    }

    /// Makes a key that agrees on secrets, to open what was sealed to its point.
    public static func agreement(_ access: Access) throws -> EnclaveKey {
        try available()
        let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(accessControl: access.control())
        return EnclaveKey(stored: key.dataRepresentation, point: key.publicKey.x963Representation)
    }

    /// Signs a SHA-256 digest that somebody else computed.
    public static func sign(digest: Data, with stored: Data, reason: String) throws -> Data {
        guard digest.count == Given.byteCount else { throw KeyFailure("the digest has \(digest.count) bytes") }
        let key = try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: stored, authenticationContext: context(reason))
        return try key.signature(for: Given(bytes: [UInt8](digest))).derRepresentation
    }

    /// Agrees on a secret with somebody else's point.
    public static func agree(with peer: Data, using stored: Data, reason: String) throws -> Data {
        let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(dataRepresentation: stored, authenticationContext: context(reason))
        return try key.sharedSecretFromKeyAgreement(with: P256.KeyAgreement.PublicKey(x963Representation: peer)).withUnsafeBytes { Data($0) }
    }

    private static func available() throws {
        guard SecureEnclave.isAvailable else { throw KeyFailure("this device has no Secure Enclave") }
    }

    private static func context(_ reason: String) -> LAContext {
        let context = LAContext()
        context.localizedReason = reason
        return context
    }
}

private struct Given: Digest {
    static let byteCount = 32
    let bytes: [UInt8]

    func withUnsafeBytes<R>(_ body: (UnsafeRawBufferPointer) throws -> R) rethrows -> R { try bytes.withUnsafeBytes(body) }
    func makeIterator() -> Array<UInt8>.Iterator { bytes.makeIterator() }
    var description: String { "a SHA-256 digest" }
}
