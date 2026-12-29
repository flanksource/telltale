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
    /// Empty for a phone that only administers.
    var name: String
    var person: String
    var keys: PhoneKeys
    /// Who it administers as, as organization/name, and the vault's hub.
    var administrator: String?
    var hub: String?
    /// There while the others have to sign that it administers.
    var joining: Met?
    /// True for a new vault until somebody compared it with the page.
    var isNew: Bool?
    var environment: String?

    /// Who a phone becomes that joins as an administrator.
    struct Met: Codable, Equatable { var administrator, person, hub, environment: String }

    var id: String { name.isEmpty ? administrator ?? "" : "\(organization)/\(name)" }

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

    var hasJoined: Bool {
        FileManager.default.fileExists(atPath: Self.network.path) && (name.isEmpty ? administrator != nil : FileManager.default.fileExists(atPath: Self.signed.path))
    }

    /// The core has an invite that this phone answered.
    static var isJoining: Bool { FileManager.default.fileExists(atPath: folder.appendingPathComponent("ledgers/joining.json").path) }

    /// Whether the core takes a person's name, whom others have to tell apart.
    static func isPlain(_ name: String) -> Bool {
        let letters = CharacterSet.letters.union(.decimalDigits).union(CharacterSet(charactersIn: "._-+@"))
        return !name.isEmpty && name.utf8.count <= 100 && name.unicodeScalars.allSatisfy(letters.contains)
    }

    func save() throws {
        try Self.prepareFolder()
        try Self.write(JSONEncoder().encode(self), to: Self.file)
    }

    /// Makes the keys, has Apple vouch for them, and writes what administrators
    /// need. With a hub, it is for a new vault there, which this phone administers.
    static func make(organization: String, name: String, person: String, hub: String? = nil, environment: String? = nil) async throws -> PhoneMember {
        for text in [organization, name, person] where text.isEmpty || text.contains(where: { $0 == "/" || $0.isWhitespace }) {
            throw Problem("“\(text)” can’t be a name. Leave out spaces and slashes.")
        }
        // Once there are keys, the names stay as they are.
        if hub != nil {
            guard isPlain(person) else { throw Problem("“\(person)” can’t be your name here. Use only letters, digits and any of . _ - + @") }
            guard name != person else { throw Problem("This iPhone needs another name than you, such as \(person)-iphone.") }
        }
        let member = PhoneMember(organization: organization, name: name, person: person, keys: try .make(), administrator: hub.map { _ in "\(organization)/\(person)" }, hub: hub, isNew: hub.map { _ in true }, environment: environment)
        var enrol: [String: Any] = [
            "organization": organization, "name": name, "role": "device", "person": person,
            "signKey": member.keys.sign.point.base64EncodedString(), "shareKey": member.keys.share.point.base64EncodedString(),
        ]
        let hash = try JSONDecoder().decode(Data.self, from: await Core.call(["op": "attest", "enrol": enrol]))
        enrol["device"] = try await device(vouchingFor: hash)
        try prepareFolder()
        try write(JSONSerialization.data(withJSONObject: enrol, options: [.prettyPrinted, .sortedKeys]), to: member.request)
        try member.save()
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
        #if DEBUG
        if let folder = testFiles, FileManager.default.fileExists(atPath: folder.appendingPathComponent("link.txt").path) {
            try Data(hash.base64EncodedString().utf8).write(to: folder.appendingPathComponent("attest.txt"), options: .atomic)
            while !FileManager.default.fileExists(atPath: folder.appendingPathComponent("device.json").path) { try await Task.sleep(for: .milliseconds(100)) }
            return try simulated()["device"] as? [String: Any] ?? [:]
        }
        #endif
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

    #if DEBUG && targetEnvironment(simulator)
    static var testFiles: URL? { ProcessInfo.processInfo.environment["TELLTALE_TEST_FILES"].map { URL(fileURLWithPath: $0) } }

    /// What a test's Apple answered, and the root that a test vault has to believe.
    static func simulated() throws -> [String: Any] {
        guard let folder = testFiles else { return [:] }
        return try JSONSerialization.jsonObject(with: Data(contentsOf: folder.appendingPathComponent("device.json"))) as? [String: Any] ?? [:]
    }
    #endif

    /// Where the core keeps its files, for a phone without keys.
    static var places: [String: Any] {
        ["name": "", "network": network.path, "member": signed.path, "directory": folder.appendingPathComponent("ledgers").path]
    }

    var identity: [String: Any] {
        var all = Self.places
        all["name"] = name.isEmpty ? "" : id
        all["signKey"] = keys.sign.point.base64EncodedString()
        all["shareKey"] = keys.share.point.base64EncodedString()
        all["readKey"] = keys.read.point.base64EncodedString()
        all["administrator"] = administrator
        all["adminKey"] = keys.admin?.point.base64EncodedString()
        all["hub"] = hub
        return all
    }

    /// Forgets the keys for good.
    static func forget() throws {
        if FileManager.default.fileExists(atPath: folder.path) { try FileManager.default.removeItem(at: folder) }
    }

    /// Forgets who this phone would be, and keeps a code that it claimed.
    static func forgetKeys() throws {
        if FileManager.default.fileExists(atPath: file.path) { try FileManager.default.removeItem(at: file) }
    }

    static func prepareFolder() throws {
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true, attributes: [.protectionKey: FileProtectionType.complete])
        var values = URLResourceValues(), url = folder
        values.isExcludedFromBackup = true
        try url.setResourceValues(values)
    }

    private static func write(_ data: Data, to file: URL) throws {
        try data.write(to: file, options: [.atomic, .completeFileProtection])
    }
}
