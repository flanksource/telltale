// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "TelltaleVault",
    platforms: [.macOS(.v13)],
    targets: [.executableTarget(name: "telltale-enclave")]
)
