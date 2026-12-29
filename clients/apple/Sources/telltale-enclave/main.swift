// telltale-enclave makes and uses P-256 keys in this Mac's Secure Enclave, for
// telltale. It reads a request as JSON from each line of stdin, and answers each with a
// line of JSON. One finger is for everything until stdin ends. What it gives as a key is
// encrypted by the Secure Enclave, and of no use on another Mac.
import Foundation
import VaultKeys

struct Request: Decodable {
    var op: String
    var key: Data?
    var digest: Data?
    var peer: Data?
    var reason: String?
    var access: Access?
    var fingers: Data?
}

struct Response: Encodable {
    var key: Data?
    var publicKey: Data?
    var fingers: Data?
    var signature: Data?
    var secret: Data?
    /// Only of a request that failed.
    var code: KeyFailure.Code?
    var message: String?
}

func required<T>(_ value: T?, _ name: String) throws -> T {
    guard let value else { throw KeyFailure(.badRequest, "the request needs \(name)") }
    return value
}

let touch = Touch()

func answer(_ request: Request) throws -> Response {
    let reason = request.reason ?? "use your vault key"
    switch request.op {
    case "check":
        try EnclaveKey.available(required(request.access, "access"))
        return Response()
    case "create-signing":
        let made = try EnclaveKey.signing(required(request.access, "access"))
        return Response(key: made.stored, publicKey: made.point, fingers: made.fingers)
    case "create-agreement":
        let made = try EnclaveKey.agreement(required(request.access, "access"))
        return Response(key: made.stored, publicKey: made.point, fingers: made.fingers)
    case "sign":
        return Response(signature: try touch.sign(digest: required(request.digest, "digest"), with: required(request.key, "key"), reason: reason))
    case "agree":
        return Response(secret: try touch.agree(with: required(request.peer, "peer"), using: required(request.key, "key"), reason: reason))
    default:
        throw KeyFailure(.badRequest, "there is no operation \(request.op)")
    }
}

func respond(_ response: Response) {
    // Every part of it can be encoded.
    FileHandle.standardOutput.write(try! JSONEncoder().encode(response) + Data("\n".utf8))
}

if CommandLine.arguments.dropFirst() != ["serve"] || isatty(STDIN_FILENO) == 1 {
    print("""
    telltale-enclave keeps vault keys in this Mac's Secure Enclave. telltale starts it
    when it needs one, so there is nothing to run by hand. Make your keys with:

      telltale vault keys
    """)
    exit(CommandLine.arguments.dropFirst().allSatisfy { ["-h", "--help"].contains($0) } ? 0 : 2)
}

while let line = readLine() {
    var fingers: Data?
    do {
        let request: Request
        do {
            request = try JSONDecoder().decode(Request.self, from: Data(line.utf8))
        } catch {
            throw KeyFailure(.badRequest, "the request is not what this telltale-enclave knows: \(error)")
        }
        fingers = request.fingers
        respond(try answer(request))
    } catch {
        let failure = KeyFailure(error, fingers: fingers)
        respond(Response(code: failure.code, message: failure.description))
    }
}
