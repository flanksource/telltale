import CryptoKit
import Foundation
import LocalAuthentication
import VaultKeys

struct Problem: LocalizedError {
    var errorDescription: String?
    init(_ text: String) { errorDescription = text }
}

/// KeysEnded is when this phone's keys are of no use any more, for good.
struct KeysEnded: LocalizedError {
    var errorDescription: String? {
        "The faces or fingers of this iPhone are others than when its keys were made, or the keys are damaged. That ends them for good, so this iPhone has to join again."
    }
}

/// PhoneKeys are P-256 keys in this phone's Secure Enclave. What is stored
/// is encrypted by it, and of no use on another phone.
struct PhoneKeys: Codable {
    /// sign states things for the phone, and lets read read for an hour.
    let sign: EnclaveKey
    /// share opens the phone's share.
    let share: EnclaveKey
    /// read needs only an unlocked phone. Administrators don't enrol it.
    let read: EnclaveKey
    /// admin signs for the organization. A phone that joined with an earlier version has none.
    var admin: EnclaveKey?

    #if targetEnvironment(simulator)
    // A simulator can't make a key that needs a face. See Faces.
    private static let person = Access.unlocked
    #else
    private static let person = Access.person
    #endif

    static func make() throws -> PhoneKeys {
        try faced { PhoneKeys(sign: try .signing(person), share: try .agreement(person), read: try .signing(.unlocked), admin: try .signing(person)) }
    }

    /// These, with one to administer.
    func administering() throws -> PhoneKeys {
        guard admin == nil else { return self }
        var keys = self
        keys.admin = try Self.faced { try .signing(Self.person) }
        return keys
    }

    private static func faced<Made>(_ make: () throws -> Made) throws -> Made {
        do {
            try EnclaveKey.available(.person)
            return try make()
        } catch let failure as KeyFailure where failure.code == .noFinger {
            throw Problem("Set up Face ID or Touch ID on this iPhone first. Reading and each approval need it.")
        }
    }

    static var biometrics: String {
        let context = LAContext()
        _ = context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil)
        return context.biometryType == .touchID ? "Touch ID" : "Face ID"
    }
}

/// Faces uses the keys for one thing that somebody does. It asks for a face once for
/// that, and once more if the hour of reading is over.
final class Faces {
    private let keys: PhoneKeys
    private let reason: String
    private let isOne: Bool
    private let acting = Touch(), reading = Touch(), unlocked = Touch()
    private(set) var ended = false
    #if targetEnvironment(simulator)
    private var asked: Set<String> = []
    #endif

    /// Reason is shown with the request where the phone has Touch ID. One is for a new
    /// vault, where the same face also lets the phone read what it just made.
    init(keys: PhoneKeys, reason: String, one: Bool = false) { (self.keys, self.reason, isOne) = (keys, reason, one) }

    /// Key is one of mobile.Key in Go.
    func use(_ key: Int32, _ input: Data) throws -> Data {
        do {
            switch key {
            case 0:
                try standIn(reason)
                return try acting.sign(digest: input, with: keys.sign.stored, reason: reason)
            case 1:
                try standIn(reason)
                return try acting.agree(with: input, using: keys.share.stored, reason: reason)
            case 2:
                return try unlocked.sign(digest: input, with: keys.read.stored, reason: "")
            case 3:
                let hour = "Read your vault for an hour"
                try standIn(hour)
                return try reading.sign(digest: input, with: keys.sign.stored, reason: hour)
            case 4, 5:
                guard let admin = keys.admin else { throw Problem("This iPhone has no key to administer a vault.") }
                let isActing = key == 4 || isOne
                let why = isActing ? reason : "Read your vault for an hour"
                try standIn(why)
                return try (isActing ? acting : reading).sign(digest: input, with: admin.stored, reason: why)
            default:
                throw Problem("This app has no key \(key).")
            }
        } catch {
            throw said(KeyFailure(error, fingers: keys.sign.fingers), error)
        }
    }

    private func said(_ failure: KeyFailure, _ error: Error) -> Error {
        if error is Problem { return error }
        let face = PhoneKeys.biometrics
        switch failure.code {
        case .cancelled: return Problem("\(face) was cancelled, so nothing was done.")
        case .notRecognized: return Problem("\(face) didn’t recognize you, so nothing was done. Try again.")
        case .noFinger: return Problem("\(face) can’t be used now. Lock and unlock this iPhone, and try again.")
        case .locked: return Problem("Unlock this iPhone first.")
        case .fingersChanged, .unusable:
            ended = true
            return KeysEnded()
        default: return Problem(failure.description)
        }
    }

    /// Asks in a simulator, whose keys don't.
    private func standIn(_ reason: String) throws {
        #if targetEnvironment(simulator)
        guard asked.insert(reason).inserted else { return }
        let shown = DispatchSemaphore(value: 0)
        var refusal: Error?
        LAContext().evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, localizedReason: reason) { matches, error in
            if !matches { refusal = error ?? Problem("That face is not yours.") }
            shown.signal()
        }
        shown.wait()
        if let refusal { throw refusal }
        #if DEBUG
        // The test counts them.
        if let folder = ProcessInfo.processInfo.environment["TELLTALE_TEST_FILES"] {
            let file = URL(fileURLWithPath: folder).appendingPathComponent("faces.txt")
            let before = (try? Data(contentsOf: file)) ?? Data()
            try (before + Data((reason + "\n").utf8)).write(to: file)
        }
        #endif
        #endif
    }
}
