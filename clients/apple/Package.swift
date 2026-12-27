// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "TelltaleVault",
    platforms: [.macOS(.v13), .iOS(.v16)],
    products: [
        .library(name: "VaultKeys", targets: ["VaultKeys"]),
        .library(name: "VaultUI", targets: ["VaultUI"]),
    ],
    targets: [
        // Keys in the Secure Enclave, for a Mac and an iPhone.
        .target(name: "VaultKeys"),
        .executableTarget(name: "telltale-enclave", dependencies: ["VaultKeys"]),
        .testTarget(name: "VaultKeysTests", dependencies: ["VaultKeys"]),
        // Models and screens, without AppKit, so that an iPhone app can use them.
        .target(name: "VaultUI", resources: [.embedInCode("Logos")]),
        // The vault as the telltale command gives it. Only a Mac can run one.
        .target(name: "VaultCLI", dependencies: ["VaultUI"]),
        .executableTarget(name: "telltale-vault-app", dependencies: ["VaultUI", "VaultCLI"], exclude: ["Info.plist"]),
        .testTarget(name: "VaultUITests", dependencies: ["VaultUI", "VaultCLI"], resources: [.copy("Fixtures")]),
    ]
)
