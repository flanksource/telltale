// telltale-enclave makes and uses P-256 keys in this Mac's Secure Enclave. It
// reads one request as JSON from stdin, and answers with JSON. What it gives as
// a key is encrypted by the Secure Enclave, and of no use on another Mac.
import CryptoKit
import Foundation
import LocalAuthentication

struct Request: Decodable {
    var op: String
    var key: Data?
    var digest: Data?
    var peer: Data?
    var reason: String?
    var biometric: Bool?
}

struct Response: Encodable {
    var key: Data?
    var publicKey: Data?
    var signature: Data?
    var secret: Data?
}

struct Failure: Error, CustomStringConvertible {
    var description: String
}

/// Given is a digest that somebody else computed.
struct Given: Digest {
    static let byteCount = 32
    let bytes: [UInt8]

    func withUnsafeBytes<R>(_ body: (UnsafeRawBufferPointer) throws -> R) rethrows -> R {
        try bytes.withUnsafeBytes(body)
    }
    func makeIterator() -> Array<UInt8>.Iterator { bytes.makeIterator() }
    var description: String { "a SHA-256 digest" }
}

func required(_ value: Data?, _ name: String) throws -> Data {
    guard let value else { throw Failure(description: "the request needs \(name)") }
    return value
}

/// access lets a key be used only while the Mac is unlocked. With biometric it
/// also needs a finger that was enrolled when the key was made.
func access(biometric: Bool) throws -> SecAccessControl {
    var error: Unmanaged<CFError>?
    let flags: SecAccessControlCreateFlags = biometric ? [.privateKeyUsage, .biometryCurrentSet] : [.privateKeyUsage]
    guard let control = SecAccessControlCreateWithFlags(nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly, flags, &error) else {
        throw Failure(description: "access control: \(String(describing: error?.takeRetainedValue()))")
    }
    return control
}

func answer(_ request: Request) throws -> Response {
    guard SecureEnclave.isAvailable else { throw Failure(description: "this Mac has no Secure Enclave") }
    let context = LAContext()
    context.localizedReason = request.reason ?? "use your vault key"
    switch request.op {
    case "create-signing":
        let key = try SecureEnclave.P256.Signing.PrivateKey(accessControl: access(biometric: request.biometric ?? true))
        return Response(key: key.dataRepresentation, publicKey: key.publicKey.x963Representation)
    case "create-agreement":
        let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(accessControl: access(biometric: request.biometric ?? true))
        return Response(key: key.dataRepresentation, publicKey: key.publicKey.x963Representation)
    case "sign":
        let digest = try required(request.digest, "digest")
        guard digest.count == Given.byteCount else { throw Failure(description: "the digest has \(digest.count) bytes") }
        let key = try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: required(request.key, "key"), authenticationContext: context)
        return Response(signature: try key.signature(for: Given(bytes: [UInt8](digest))).derRepresentation)
    case "agree":
        let key = try SecureEnclave.P256.KeyAgreement.PrivateKey(dataRepresentation: required(request.key, "key"), authenticationContext: context)
        let peer = try P256.KeyAgreement.PublicKey(x963Representation: required(request.peer, "peer"))
        return Response(secret: try key.sharedSecretFromKeyAgreement(with: peer).withUnsafeBytes { Data($0) })
    default:
        throw Failure(description: "there is no operation \(request.op)")
    }
}

do {
    let request = try JSONDecoder().decode(Request.self, from: FileHandle.standardInput.readDataToEndOfFile())
    FileHandle.standardOutput.write(try JSONEncoder().encode(answer(request)))
} catch let error as NSError where error.domain == NSOSStatusErrorDomain && error.code == Int(errSecInteractionNotAllowed) {
    FileHandle.standardError.write(Data("telltale-enclave: unlock this Mac first: its keys work only while it is unlocked\n".utf8))
    exit(1)
} catch {
    FileHandle.standardError.write(Data("telltale-enclave: \(error)\n".utf8))
    exit(1)
}
