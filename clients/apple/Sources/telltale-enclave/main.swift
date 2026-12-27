// telltale-enclave makes and uses P-256 keys in this Mac's Secure Enclave. It
// reads one request as JSON from stdin, and answers with JSON. What it gives as
// a key is encrypted by the Secure Enclave, and of no use on another Mac.
import Foundation
import Security
import VaultKeys

struct Request: Decodable {
    var op: String
    var key: Data?
    var digest: Data?
    var peer: Data?
    var reason: String?
    var access: Access?
}

struct Response: Encodable {
    var key: Data?
    var publicKey: Data?
    var signature: Data?
    var secret: Data?
}

func required<T>(_ value: T?, _ name: String) throws -> T {
    guard let value else { throw KeyFailure("the request needs \(name)") }
    return value
}

func answer(_ request: Request) throws -> Response {
    let reason = request.reason ?? "use your vault key"
    switch request.op {
    case "create-signing":
        let made = try EnclaveKey.signing(required(request.access, "access"))
        return Response(key: made.stored, publicKey: made.point)
    case "create-agreement":
        let made = try EnclaveKey.agreement(required(request.access, "access"))
        return Response(key: made.stored, publicKey: made.point)
    case "sign":
        return Response(signature: try EnclaveKey.sign(digest: required(request.digest, "digest"), with: required(request.key, "key"), reason: reason))
    case "agree":
        return Response(secret: try EnclaveKey.agree(with: required(request.peer, "peer"), using: required(request.key, "key"), reason: reason))
    default:
        throw KeyFailure("there is no operation \(request.op)")
    }
}

do {
    let request = try JSONDecoder().decode(Request.self, from: FileHandle.standardInput.readDataToEndOfFile())
    FileHandle.standardOutput.write(try JSONEncoder().encode(answer(request)))
} catch let error as NSError where error.domain == NSOSStatusErrorDomain && error.code == Int(errSecInteractionNotAllowed) {
    FileHandle.standardError.write(Data("telltale-enclave: unlock this Mac first: its keys work only while it is unlocked, or for a service once it was\n".utf8))
    exit(1)
} catch {
    FileHandle.standardError.write(Data("telltale-enclave: \(error)\n".utf8))
    exit(1)
}
