import AVFoundation
import SwiftUI
import VisionKit

/// CodeField takes a code by the camera, or its link as text.
struct CodeField: View {
    var hint: String
    var found: (String) -> Void
    @State private var link = ""
    @State private var isScanning = false
    @State private var problem: String?

    var body: some View {
        Section {
            if DataScannerViewController.isSupported {
                Button { scan() } label: { Label("Scan the code", systemImage: "qrcode.viewfinder") }
            }
            TextField("Or paste its link", text: $link).textInputAutocapitalization(.never).autocorrectionDisabled().keyboardType(.URL)
            Button("Continue") { found(link.trimmingCharacters(in: .whitespacesAndNewlines)) }.disabled(link.isEmpty)
            if let problem { Text(problem).foregroundStyle(.red) }
        } footer: { Text(hint) }
        .sheet(isPresented: $isScanning) {
            Scanner { text in
                isScanning = false
                found(text)
            }
            .ignoresSafeArea()
        }
    }

    private func scan() {
        problem = nil
        Task {
            guard await AVCaptureDevice.requestAccess(for: .video), DataScannerViewController.isAvailable else {
                problem = "The camera can’t be used. Allow it in Settings, or paste the link."
                return
            }
            isScanning = true
        }
    }
}

private struct Scanner: UIViewControllerRepresentable {
    var found: (String) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(found) }

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let scanner = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])], isHighlightingEnabled: true)
        scanner.delegate = context.coordinator
        try? scanner.startScanning()
        return scanner
    }

    func updateUIViewController(_ scanner: DataScannerViewController, context: Context) {}

    final class Coordinator: NSObject, DataScannerViewControllerDelegate {
        private var found: ((String) -> Void)?
        init(_ found: @escaping (String) -> Void) { self.found = found }

        func dataScanner(_ scanner: DataScannerViewController, didAdd added: [RecognizedItem], allItems: [RecognizedItem]) {
            for case .barcode(let code) in added {
                guard let text = code.payloadStringValue, let found else { continue }
                // One code, however long the camera looks at it.
                self.found = nil
                scanner.stopScanning()
                found(text)
            }
        }
    }
}
