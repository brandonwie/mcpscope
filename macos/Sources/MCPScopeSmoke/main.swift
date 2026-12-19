import Foundation
import MCPScopeCore

// End-to-end Swift <-> Go JSON contract smoke test (runs with Command Line Tools; no Xcode required).
@main
struct MCPScopeSmoke {
    static func main() async {
        do {
            try await run()
            print("MCPScopeSmoke: PASS (all standalone Go <-> Swift JSON contracts verified)")
        } catch {
            fputs("MCPScopeSmoke: FAIL: \(error)\n", stderr)
            exit(1)
        }
    }

    static func run() async throws {
        let fm = FileManager.default
        let tmpDir = fm.temporaryDirectory.appendingPathComponent("mcpscope-swift-smoke-\(UUID().uuidString)")
        try fm.createDirectory(at: tmpDir, withIntermediateDirectories: true)
        defer { try? fm.removeItem(at: tmpDir) }

        let repoDir = tmpDir.appendingPathComponent("demo-repo")
        try fm.createDirectory(at: repoDir, withIntermediateDirectories: true)
        let manifestPath = tmpDir.appendingPathComponent("manifest.json").path

        // Write a sample untracked .mcp.json containing Notion + safe secret:/ ref
        let sampleMCP = """
        {
          "mcpServers": {
            "notion": { "type": "http", "url": "https://mcp.notion.com/mcp" },
            "pg": { "command": "uvx", "args": ["postgres-mcp", "--dsn", "secret:/acme-prod/readonly"] }
          }
        }
        """
        try sampleMCP.write(to: repoDir.appendingPathComponent(".mcp.json"), atomically: true, encoding: .utf8)

        let runner = try CLIRunner(manifestPath: manifestPath)
        try await runner.ensureInitialized()

        // 1. Scan must mark secret ref safely (NOT containsSecrets!)
        let scan = try await runner.scan(rootPath: tmpDir.path)
        guard let firstCfg = scan.configs.first, firstCfg.hasSecretRefs == true, !firstCfg.containsSecrets else {
            throw NSError(domain: "MCPScopeSmoke", code: 1, userInfo: [NSLocalizedDescriptionKey: "scan secret-ref classification failed"])
        }

        // 2. Audit returns valid RepoAudit with plan_sha256
        let aud = try await runner.audit(repoPath: repoDir.path)
        guard let repoAud = aud.repos.first, !repoAud.planSHA256.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 2, userInfo: [NSLocalizedDescriptionKey: "audit missing repo or plan_sha256"])
        }

        // 3. Adopt with backup + restore round-trip
        let adopted = try await runner.adopt(
            repoPath: repoDir.path,
            planSHA: repoAud.planSHA256,
            takeoverForeign: true
        )
        guard adopted.mode == "adopted", let backupID = adopted.backupID, !backupID.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 3, userInfo: [NSLocalizedDescriptionKey: "adopt failed: \(adopted)"])
        }

        let liveStatus = try await runner.status()
        guard liveStatus.repos.contains(where: { $0.slug == "demo-repo" }) else {
            throw NSError(domain: "MCPScopeSmoke", code: 4, userInfo: [NSLocalizedDescriptionKey: "status missing adopted repo"])
        }

        // 4. Switch storage mode to Single Central Folder and back to Repo-Local (.local/mcpscope)
        let toCentral = try await runner.setMount(mode: "central", repo: "demo-repo")
        guard toCentral.effectiveMount == "central" else {
            throw NSError(domain: "MCPScopeSmoke", code: 7, userInfo: [NSLocalizedDescriptionKey: "mount central failed: \(toCentral)"])
        }
        if fm.fileExists(atPath: repoDir.appendingPathComponent(".local/mcpscope").path) {
            throw NSError(domain: "MCPScopeSmoke", code: 8, userInfo: [NSLocalizedDescriptionKey: ".local/mcpscope still exists after switching to central"])
        }
        let toLocal = try await runner.setMount(mode: "local_stub", repo: "demo-repo")
        guard toLocal.effectiveMount == "local_stub" else {
            throw NSError(domain: "MCPScopeSmoke", code: 9, userInfo: [NSLocalizedDescriptionKey: "mount local_stub failed: \(toLocal)"])
        }

        let doc = try await runner.doctor()
        guard doc.checks.contains(where: { $0.name == "manifest.validate" && $0.status == "ok" }) else {
            throw NSError(domain: "MCPScopeSmoke", code: 5, userInfo: [NSLocalizedDescriptionKey: "doctor missing manifest.validate ok"])
        }

        let restored = try await runner.restore(backupID: backupID)
        guard !restored.restoredItems.isEmpty else {
            throw NSError(domain: "MCPScopeSmoke", code: 6, userInfo: [NSLocalizedDescriptionKey: "restore returned no restored items"])
        }
    }
}
