// swift-tools-version:5.10
import PackageDescription

let package = Package(
    name: "MCPScope",
    platforms: [.macOS(.v14)],
    products: [
        .executable(name: "MCPScopeApp", targets: ["MCPScopeApp"]),
        .executable(name: "mcpscope-swift-smoke", targets: ["MCPScopeSmoke"]),
        .executable(name: "mcpscope-snapshots", targets: ["MCPScopeSnapshots"]),
    ],
    targets: [
        .target(name: "MCPScopeCore"),
        .target(name: "MCPScopeUI", dependencies: ["MCPScopeCore"]),
        .executableTarget(name: "MCPScopeApp", dependencies: ["MCPScopeCore", "MCPScopeUI"]),
        .executableTarget(name: "MCPScopeSmoke", dependencies: ["MCPScopeCore", "MCPScopeUI"]),
        .executableTarget(name: "MCPScopeSnapshots", dependencies: ["MCPScopeCore", "MCPScopeUI"]),
    ]
)
