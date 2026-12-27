import CryptoKit
import VaultKeys
import XCTest

/// These run on a Mac and in an iPhone simulator. A key for a person needs a
/// finger or a face, so it can only be tried by hand.
final class EnclaveKeyTests: XCTestCase {
    func testAgreesOnWhatTheOtherSideComputes() throws {
        for access in [Access.unlocked, .service] {
            let key = try EnclaveKey.agreement(access)
            let other = P256.KeyAgreement.PrivateKey()
            let theirs = try other.sharedSecretFromKeyAgreement(with: P256.KeyAgreement.PublicKey(x963Representation: key.point)).withUnsafeBytes { Data($0) }
            XCTAssertEqual(try EnclaveKey.agree(with: other.publicKey.x963Representation, using: key.stored, reason: "test"), theirs)
        }
    }

    /// The keeper in Go depends on this.
    func testAgreesWithItselfOnTheSameSecretEachTime() throws {
        let key = try EnclaveKey.agreement(.service)
        let first = try EnclaveKey.agree(with: key.point, using: key.stored, reason: "test")
        XCTAssertEqual(first.count, 32)
        XCTAssertEqual(first, try EnclaveKey.agree(with: key.point, using: key.stored, reason: "test"))
    }

    func testSignsADigest() throws {
        let key = try EnclaveKey.signing(.unlocked)
        let digest = SHA256.hash(data: Data("a statement".utf8))
        let signature = try EnclaveKey.sign(digest: Data(digest), with: key.stored, reason: "test")
        let point = try P256.Signing.PublicKey(x963Representation: key.point)
        XCTAssertTrue(point.isValidSignature(try P256.Signing.ECDSASignature(derRepresentation: signature), for: digest))
        XCTAssertThrowsError(try EnclaveKey.sign(digest: Data("short".utf8), with: key.stored, reason: "test"))
    }
}
