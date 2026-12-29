// VaultKeys makes and uses P-256 keys in the Secure Enclave of a Mac or an
// iPhone. What it gives to store is encrypted by the Secure Enclave, and of no
// use on another device.
import CryptoKit
import Foundation
import LocalAuthentication

/// KeyFailure says what is wrong in a way that a program can act on, and what the
/// system said of it.
public struct KeyFailure: Error, CustomStringConvertible {
    public enum Code: String, Codable, Sendable {
        case cancelled
        case locked
        case noEnclave = "no-enclave"
        case noFinger = "no-finger"
        case notRecognized = "not-recognized"
        /// The fingers or faces of the device are others than when the key was made.
        case fingersChanged = "fingers-changed"
        /// The key is of another device, or damaged.
        case unusable
        case badRequest = "bad-request"
        case other
    }
    public var code: Code
    public var description: String
    public init(_ code: Code, _ description: String) { (self.code, self.description) = (code, description) }

    /// Reads an error of the system. Fingers are those from when the key was made.
    public init(_ error: Error, fingers: Data? = nil) {
        if let known = error as? KeyFailure { self = known; return }
        let system = error as NSError
        self.init(Self.code(of: system, fingers: fingers), "\(system.domain) \(system.code): \(system.localizedDescription)")
    }

    private static func code(of error: NSError, fingers: Data?) -> Code {
        switch (error.domain, error.code) {
        case (LAError.errorDomain, LAError.userCancel.rawValue), (LAError.errorDomain, LAError.appCancel.rawValue),
             (LAError.errorDomain, LAError.systemCancel.rawValue), (LAError.errorDomain, LAError.userFallback.rawValue),
             (NSOSStatusErrorDomain, Int(errSecUserCanceled)), ("CryptoTokenKit", -4):
            return .cancelled
        case (LAError.errorDomain, LAError.biometryNotEnrolled.rawValue), (LAError.errorDomain, LAError.biometryNotAvailable.rawValue),
             (LAError.errorDomain, LAError.passcodeNotSet.rawValue):
            return .noFinger
        case (LAError.errorDomain, LAError.authenticationFailed.rawValue), (LAError.errorDomain, LAError.biometryLockout.rawValue):
            return .notRecognized
        case (NSOSStatusErrorDomain, Int(errSecInteractionNotAllowed)):
            return .locked
        default:
            // The Secure Enclave does not say why it refuses a key.
            if let fingers, fingers != EnclaveKey.fingers() { return .fingersChanged }
            return error.domain == "CryptoTokenKit" ? .unusable : .other
        }
    }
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
            throw KeyFailure(.other, "access control: \(String(describing: error?.takeRetainedValue()))")
        }
        return control
    }
}

/// EnclaveKey is what to store of a key, and its public half as an uncompressed
/// point.
public struct EnclaveKey: Codable, Equatable, Sendable {
    public var stored: Data
    public var point: Data
    /// What the device's fingers or faces were, for a key that needs one. It says only
    /// whether they are the same.
    public var fingers: Data?

    public init(stored: Data, point: Data, fingers: Data? = nil) { (self.stored, self.point, self.fingers) = (stored, point, fingers) }

    /// Makes a key that signs.
    public static func signing(_ access: Access) throws -> EnclaveKey {
        try available(access)
        let key = try SecureEnclave.P256.Signing.PrivateKey(accessControl: access.control())
        return EnclaveKey(stored: key.dataRepresentation, point: key.publicKey.x963Representation, fingers: access == .person ? fingers() : nil)
    }

    /// Makes a key that agrees on secrets, to open what was sealed to its point.
    public static func agreement(_ access: Access) throws -> EnclaveKey {
        try available(access)
        let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(accessControl: access.control())
        return EnclaveKey(stored: key.dataRepresentation, point: key.publicKey.x963Representation, fingers: access == .person ? fingers() : nil)
    }

    /// Whether this device can make a key with that access. It asks nobody for anything.
    public static func available(_ access: Access) throws {
        guard SecureEnclave.isAvailable else { throw KeyFailure(.noEnclave, "this device has no Secure Enclave") }
        guard access == .person else { return }
        var problem: NSError?
        guard LAContext().canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: &problem) else {
            throw KeyFailure(.noFinger, problem?.localizedDescription ?? "no finger or face is enrolled")
        }
    }

    /// An opaque value that changes when a finger or face is added or removed.
    static func fingers() -> Data? {
        let context = LAContext()
        guard context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil) else { return nil }
        return context.evaluatedPolicyDomainState
    }
}

/// Touch is one request for a finger or face, for everything that is done with it. The
/// device asks at the first use of a key that needs a person.
public final class Touch {
    private var context = LAContext()

    public init() {}

    /// Signs a SHA-256 digest that somebody else computed.
    public func sign(digest: Data, with stored: Data, reason: String) throws -> Data {
        guard digest.count == Given.byteCount else { throw KeyFailure(.badRequest, "the digest has \(digest.count) bytes") }
        return try use(reason) { context in
            let key = try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: stored, authenticationContext: context)
            return try key.signature(for: Given(bytes: [UInt8](digest))).derRepresentation
        }
    }

    /// Agrees on a secret with somebody else's point.
    public func agree(with peer: Data, using stored: Data, reason: String) throws -> Data {
        try use(reason) { context in
            let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(dataRepresentation: stored, authenticationContext: context)
            return try key.sharedSecretFromKeyAgreement(with: P256.KeyAgreement.PublicKey(x963Representation: peer)).withUnsafeBytes { Data($0) }
        }
    }

    /// Forgets the finger, so that the next use asks again.
    public func end() {
        context.invalidate()
        context = LAContext()
    }

    private func use(_ reason: String, _ work: (LAContext) throws -> Data) throws -> Data {
        context.localizedReason = reason
        do { return try work(context) } catch {
            // One that was refused does not count for what comes next.
            end()
            throw error
        }
    }

    deinit { context.invalidate() }
}

private struct Given: Digest {
    static let byteCount = 32
    let bytes: [UInt8]

    func withUnsafeBytes<R>(_ body: (UnsafeRawBufferPointer) throws -> R) rethrows -> R { try bytes.withUnsafeBytes(body) }
    func makeIterator() -> Array<UInt8>.Iterator { bytes.makeIterator() }
    var description: String { "a SHA-256 digest" }
}
