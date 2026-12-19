// swift-tools-version:5.10
import PackageDescription

let package = Package(
    name: "MCPScope",
    platforms: [.macOS(.v14)],
    products: [
        .executable(name: "MCPScopeApp", targets: ["MCPScopeApp"]),
        .executable(name: "mcpscope-swift-smoke", targets: ["MCPScopeSmoke"]),
    ],
    targets: [
        .target(name: "MCPScopeCore"),
        .executableTarget(name: "MCPScopeApp", dependencies: ["MCPScopeCore"]),
        .executableTarget(name: "MCPScopeSmoke", dependencies: ["MCPScopeCore"]),
    ]
)
