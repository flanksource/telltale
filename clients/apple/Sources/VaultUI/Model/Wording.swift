import Foundation

extension String {
    /// Text that somebody else wrote, with nothing in it that hides or turns
    /// around what it says.
    public var plain: String {
        var text = ""
        for scalar in unicodeScalars {
            switch scalar.properties.generalCategory {
            case .control where scalar == "\n": text += " ⏎ "
            case .control, .format, .surrogate, .privateUse, .unassigned, .lineSeparator, .paragraphSeparator:
                text += "⟨U+" + String(format: "%04X", scalar.value) + "⟩"
            default: text.unicodeScalars.append(scalar)
            }
        }
        return text
    }

    /// The name in organization/name.
    var member: String { split(separator: "/", maxSplits: 1).last.map(String.init) ?? self }

    var spaced: String { replacingOccurrences(of: "/", with: " / ").plain }
}

enum Wording {
    #if os(macOS)
    static let device = "Mac"
    #else
    static let device = "iPhone"
    #endif

    /// How long until then, as "58 minutes".
    static func remaining(_ until: Date, from now: Date, short: Bool = false) -> String {
        let seconds = Int(until.timeIntervalSince(now).rounded(.up))
        if seconds <= 0 { return "closed" }
        let (count, unit) = seconds < 60 ? (seconds, "second") : (seconds / 60, "minute")
        return short ? "\(count) \(unit.prefix(3))" : "\(count) \(unit)\(count == 1 ? "" : "s")"
    }

    static func ago(_ at: Date, from now: Date) -> String {
        let minutes = Int(now.timeIntervalSince(at) / 60)
        return minutes < 1 ? "just now" : "\(minutes) min ago"
    }

    static func clock(_ seconds: TimeInterval) -> String {
        let seconds = max(0, Int(seconds.rounded(.up)))
        return String(format: "%d:%02d", seconds / 60, seconds % 60)
    }

    static func time(_ date: Date) -> String { date.formatted(date: .omitted, time: .shortened) }
    static func exact(_ date: Date) -> String { date.formatted(date: .omitted, time: .standard) }
    static func day(_ date: Date) -> String { date.formatted(date: .abbreviated, time: .shortened) }
}

extension VaultRequest {
    /// The operation and what it is for. The rows below a title always have both
    /// as they were signed.
    var title: String {
        var words = operation.plain.replacingOccurrences(of: "-", with: " ")
        if let service = Service(operation: operation) {
            words = words.replacingOccurrences(of: service.rawValue, with: service.name, options: .caseInsensitive)
        }
        let name = words.prefix(1).uppercased() + words.dropFirst()
        if let files { return "\(name): \(files.count) file\(files.count == 1 ? "" : "s")" }
        guard input.count == 1, case .string(let target)? = input.values.first else { return name }
        return "\(name) for \(target.plain)"
    }

    /// What a list of digests is for, with a digest for each. It is nil unless every line
    /// is one, so that nothing of the text is left out.
    private var files: [(name: String, digest: String)]? {
        guard input.count == 1, case .string(var list)? = input["digests"] else { return nil }
        if list.hasSuffix("\n") { list.removeLast() }
        var files: [(name: String, digest: String)] = []
        for line in list.split(separator: "\n", omittingEmptySubsequences: false) {
            let digest = line.prefix(64), rest = line.dropFirst(64)
            guard digest.utf8.count == 64, digest.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }),
                  rest.hasPrefix("  ") || rest.hasPrefix(" *"), rest.count > 2 else { return nil }
            files.append((rest.dropFirst(2).description, digest.description))
        }
        return files
    }

    var inputs: [(name: String, value: String)] {
        if let files {
            return files.enumerated().map { ("File \($0.offset + 1) of \(files.count)", "\($0.element.name.plain), SHA-256 \($0.element.digest)") }
        }
        return input.sorted { $0.key < $1.key }.map { ($0.key.plain, $0.value.text.plain) }
    }
}
