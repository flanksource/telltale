import Foundation
import VaultUI

/// ServerLine is what the app needs of the lines that `telltale serve` prints.
enum ServerLine: Equatable {
    case address(URL), code(String)

    init?(_ line: String) {
        if let text = line.after("Telltale API: ") {
            // Anywhere else, others in the network could reach it.
            guard let url = URL(string: text), url.scheme == "http", url.host == "127.0.0.1", let port = url.port, port > 0 else { return nil }
            self = .address(url)
        } else if let code = line.after("Setup code: "), !code.isEmpty {
            self = .code(code)
        } else {
            return nil
        }
    }
}

private extension String {
    func after(_ start: String) -> String? {
        hasPrefix(start) ? dropFirst(start.count).trimmingCharacters(in: .whitespaces) : nil
    }
}

/// Lines cuts what a program prints, which comes in any pieces. One queue uses it.
final class Lines: @unchecked Sendable {
    private var rest = Data()

    func take(_ data: Data) -> [String] {
        rest += data
        var lines = rest.split(separator: 10, omittingEmptySubsequences: false)
        rest = Data(lines.removeLast())
        return lines.map { String(decoding: $0, as: UTF8.self) }
    }
}

/// TelltaleServer is a `telltale serve` of the app's own, which ends with it. It never uses
/// one that runs already: nothing shows whose that is.
@MainActor
public final class TelltaleServer: ObservableObject {
    public enum State: Equatable, Sendable {
        case stopped, starting
        case running(URL)
        case failed(String)
    }

    @Published public private(set) var state = State.stopped
    /// The last code that it printed for its setup pages. It works once.
    @Published public private(set) var code: String?

    static let arguments = ["serve", "--setup", "--host=127.0.0.1", "--port=0", "--until-stdin-ends"]

    private let telltale: URL
    private let arguments: [String]
    private var process: Process?
    /// It serves until this closes, which the system does however the app ends.
    private var hold: Pipe?
    private var said: [String] = []

    public convenience init(telltale: URL) { self.init(telltale: telltale, arguments: Self.arguments) }

    init(telltale: URL, arguments: [String]) { (self.telltale, self.arguments) = (telltale, arguments) }

    public func start() {
        if process != nil { return }
        let process = Process(), hold = Pipe(), output = Pipe(), problems = Pipe()
        process.executableURL = telltale
        process.arguments = arguments
        // A program that starts elsewhere would take settings from that folder.
        process.currentDirectoryURL = URL(fileURLWithPath: "/")
        (process.standardInput, process.standardOutput, process.standardError) = (hold, output, problems)
        (state, code, said) = (.starting, nil, [])
        follow(output, of: process)
        follow(problems, of: process)
        process.terminationHandler = { [weak self] ended in
            Task { @MainActor in self?.ended(ended) }
        }
        do {
            try process.run()
            (self.process, self.hold) = (process, hold)
        } catch {
            state = .failed("\(telltale.path) did not start: \(error.localizedDescription)")
        }
    }

    public func stop() {
        guard let process else { return }
        (self.process, self.code, state) = (nil, nil, .stopped)
        try? hold?.fileHandleForWriting.close()
        hold = nil
        if process.isRunning { process.terminate() }
    }

    private func follow(_ pipe: Pipe, of process: Process) {
        let lines = Lines()
        // Not .bytes: that reads one file at a time in the whole app, and waits for each.
        pipe.fileHandleForReading.readabilityHandler = { [weak self] file in
            let data = file.availableData
            if data.isEmpty { file.readabilityHandler = nil }
            for line in lines.take(data) {
                Task { @MainActor in self?.take(line, of: process) }
            }
        }
    }

    private func take(_ line: String, of process: Process) {
        guard process === self.process else { return }
        switch ServerLine(line) {
        case .address(let url): state = .running(url)
        case .code(let code): self.code = code
        case nil: said = (said + [line]).suffix(5)
        }
    }

    private func ended(_ process: Process) {
        guard process === self.process else { return }
        (self.process, hold, code) = (nil, nil, nil)
        state = .failed("telltale serve ended with status \(process.terminationStatus): \(said.joined(separator: "\n"))")
    }
}
