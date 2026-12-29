import DeviceCheck
import Foundation

/// KeysOutdated is of a phone that joined with an earlier version of the app.
struct KeysOutdated: LocalizedError {
    var errorDescription: String? {
        "This version needs \(PhoneKeys.biometrics) to read and to refuse too, which the keys of the version before can’t do. This iPhone has to join again."
    }
}

/// PhoneMember is who this phone is, in files that only an unlocked phone can
/// read and that no backup has. The copies of the ledgers must not go back.
struct PhoneMember: Codable {
    var organization: String
    var name: String
    var person: String
    var keys: PhoneKeys

    var id: String { "\(organization)/\(name)" }

    static let folder = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0].appendingPathComponent("vault", isDirectory: true)
    private static let file = folder.appendingPathComponent("phone.json")
    static let network = folder.appendingPathComponent("network.yaml")
    static let signed = folder.appendingPathComponent("signed.json")
    /// What administrators enrol. It has nothing secret.
    var request: URL { Self.folder.appendingPathComponent("\(name).json") }

    static func load() throws -> PhoneMember? {
        guard FileManager.default.fileExists(atPath: file.path) else { return nil }
        let data = try Data(contentsOf: file)
        // Earlier versions had two keys, one of which needed no face.
        do { return try JSONDecoder().decode(PhoneMember.self, from: data) } catch { throw KeysOutdated() }
    }

    static var hasJoined: Bool {
        FileManager.default.fileExists(atPath: network.path) && FileManager.default.fileExists(atPath: signed.path)
    }

    /// Makes the keys, has Apple vouch for them, and writes what administrators
    /// need.
    static func make(organization: String, name: String, person: String) async throws -> PhoneMember {
        for text in [organization, name, person] where text.isEmpty || text.contains(where: { $0 == "/" || $0.isWhitespace }) {
            throw Problem("“\(text)” can’t be a name. Leave out spaces and slashes.")
        }
        let member = PhoneMember(organization: organization, name: name, person: person, keys: try .make())
        var enrol: [String: Any] = [
            "organization": organization, "name": name, "role": "device", "person": person,
            "signKey": member.keys.sign.point.base64EncodedString(), "shareKey": member.keys.share.point.base64EncodedString(),
        ]
        let hash = try JSONDecoder().decode(Data.self, from: await Core.call(["op": "attest", "enrol": enrol]))
        enrol["device"] = try await device(vouchingFor: hash)
        try prepareFolder()
        try write(JSONSerialization.data(withJSONObject: enrol, options: [.prettyPrinted, .sortedKeys]), to: member.request)
        try write(JSONEncoder().encode(member), to: file)
        #if DEBUG && targetEnvironment(simulator)
        // The tests can't share a file.
        if let folder = ProcessInfo.processInfo.environment["TELLTALE_TEST_FILES"] {
            try Data(contentsOf: member.request).write(to: URL(fileURLWithPath: folder).appendingPathComponent("member.json"), options: .atomic)
        }
        #endif
        return member
    }

    private static func device(vouchingFor hash: Data) async throws -> [String: Any] {
        #if targetEnvironment(simulator)
        // A simulator has no App Attest. Only a test network takes this.
        return ["platform": "simulated", "appId": "", "attestation": ""]
        #else
        guard let app = Bundle.main.object(forInfoDictionaryKey: "TelltaleAppID") as? String else { throw Problem("The app doesn’t know its own ID.") }
        let service = DCAppAttestService.shared
        guard service.isSupported else { throw Problem("This iPhone doesn’t support App Attest.") }
        let object = try await service.attestKey(service.generateKey(), clientDataHash: hash)
        return ["platform": "ios", "appId": app, "attestation": object.base64EncodedString()]
        #endif
    }

    /// Takes the two files, if administrators enrolled these keys in them.
    func join(network: URL, signed: URL) async throws {
        let files = [(network, Self.network), (signed, Self.signed)]
        do {
            for (from, to) in files {
                let isScoped = from.startAccessingSecurityScopedResource()
                defer { if isScoped { from.stopAccessingSecurityScopedResource() } }
                try Self.write(Data(contentsOf: from), to: to)
            }
            _ = try await Core.call(["op": "join", "identity": identity])
        } catch {
            for (_, to) in files { try? FileManager.default.removeItem(at: to) }
            throw error
        }
    }

    var identity: [String: Any] {
        [
            "name": id, "signKey": keys.sign.point.base64EncodedString(), "shareKey": keys.share.point.base64EncodedString(),
            "readKey": keys.read.point.base64EncodedString(),
            "network": Self.network.path, "member": Self.signed.path, "directory": Self.folder.appendingPathComponent("ledgers").path,
        ]
    }

    /// Forgets the keys for good.
    static func forget() throws { try FileManager.default.removeItem(at: folder) }

    private static func prepareFolder() throws {
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true, attributes: [.protectionKey: FileProtectionType.complete])
        var values = URLResourceValues(), url = folder
        values.isExcludedFromBackup = true
        try url.setResourceValues(values)
    }

    private static func write(_ data: Data, to file: URL) throws {
        try data.write(to: file, options: [.atomic, .completeFileProtection])
    }
}
