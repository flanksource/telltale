// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "TelltaleVault",
    platforms: [.macOS(.v13), .iOS(.v16)],
    products: [.library(name: "VaultKeys", targets: ["VaultKeys"])],
    targets: [
        // Keys in the Secure Enclave, for a Mac and an iPhone.
        .target(name: "VaultKeys"),
        .executableTarget(name: "telltale-enclave", dependencies: ["VaultKeys"]),
        .testTarget(name: "VaultKeysTests", dependencies: ["VaultKeys"]),
    ]
)
