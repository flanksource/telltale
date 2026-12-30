import Foundation

struct Stopped: LocalizedError {
    var errorDescription: String? { "the app is ending" }
}

/// Children are the programs that the app started and that end with it.
final class Children: @unchecked Sendable {
    private let lock = NSLock()
    private var running: Set<Process> = []
    private var isStopped = false

    /// Starts one. One that finishes alone goes on after the app, such as an answer to a
    /// request, which has to be recorded and sent.
    func start(_ process: Process, finishesAlone: Bool = false) throws {
        try lock.withLock {
            if isStopped { throw Stopped() }
            try process.run()
            if !finishesAlone { running.insert(process) }
        }
    }

    func ended(_ process: Process) { lock.withLock { _ = running.remove(process) } }

    func stop() {
        let left = lock.withLock {
            isStopped = true
            return running
        }
        for process in left where process.isRunning { process.terminate() }
    }
}
