import MCPScopeCore
import SwiftUI

/// The state of one server as a sentence, with the reason, the time and the button that helps. The words are the
/// same as in the panel and in the terminal.
struct ServerAnswer: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        if server.signIn == .byAgent {
            VStack(alignment: .leading, spacing: 4) {
                Text("Signs in inside each agent").font(.headline)
                Text("MCPScope does not stand between your agents and this server. So it has no switch here, and a pause does not reach it.")
                    .font(.detail).foregroundStyle(.detail)
            }
            .fixedSize(horizontal: false, vertical: true)
        } else {
            VStack(alignment: .leading, spacing: 12) {
                let lines = store.answer(for: .server(server.name)).lines
                ForEach(lines) { line in
                    AnswerLine(line: line, server: server, isHeadline: line.id == lines[0].id)
                }
            }
        }
    }
}

private struct AnswerLine: View {
    @Environment(AppStore.self) private var store
    let line: Answer.Line
    let server: CatalogServerRow
    let isHeadline: Bool

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: Theme.gap) {
            // The symbols are not equally wide, and the sentences start at one line.
            if line.showsGlyph { GlyphView(glyph: line.glyph, size: 15).frame(width: 20, alignment: .leading) }
            VStack(alignment: .leading, spacing: 4) {
                Text(line.title).font(isHeadline ? .headline : .body)
                if let detail = line.detail { Text(detail).font(.detail).foregroundStyle(.detail) }
                if isAboutServer, let error = server.lastError, !error.isEmpty { ErrorText(error).padding(.top, 4) }
                if isAboutServer { LastFailure(server: server) }
                if let problem = line.problem {
                    remedy(for: problem).padding(.top, 4)
                } else if let title = line.button {
                    // Without an item of the status the only thing to do is to read the state again.
                    Button(title) { store.refresh() }.padding(.top, 4)
                } else if !line.showsGlyph {
                    // Nobody knows yet if it works. A test tells.
                    testButton.padding(.top, 4)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
        }
    }

    /// The last error explains a problem of the server. It does not explain a pause or a stopped service.
    private var isAboutServer: Bool { line.problem?.isTrouble(of: server.name) == true }

    @ViewBuilder
    private func remedy(for problem: AttentionItem) -> some View {
        let fix = Button(line.button ?? problem.buttonTitle) { store.fix(problem) }
            .disabled(line.glyph != .working && store.isFixing(problem))
        if problem.action == nil, problem.code == "gateway_off" {
            CopyCommandButton(problem.command)
        } else if problem.action == nil, problem.server == server.name {
            if !problem.isRemark {
                // Nothing repairs it from here. A test tells if the server still fails.
                testButton
            } else if problem.code == "off_in_codex" {
                Button(TestProblem.Repair.rewriteFiles.title) { store.rewriteConfigFiles() }
                    .disabled(store.isPending(.global(.configFiles)))
            } else {
                CopyCommandButton(problem.command)
            }
        } else if isHeadline, line.glyph != .paused {
            fix.buttonStyle(.borderedProminent)
        } else {
            // A pause is a choice, so its button is quiet.
            fix
        }
    }

    @ViewBuilder
    private var testButton: some View {
        let can = store.controls(of: server)
        if can.testObstacle == nil {
            RepoChoice(title: "Test", repos: can.testRepos) { store.testConnection(of: server.name, in: $0) }
                .fixedSize()
                .disabled(store.isTesting(server))
        }
    }
}

/// The text of an error. It can be long: six lines are visible, and Copy has all of it.
struct ErrorText: View {
    let text: String

    init(_ text: String) { self.text = text }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(text)
                .font(.detail)
                .lineLimit(6)
                .textSelection(.enabled)
                .help(text)
            Button("Copy") { Clipboard.copy(text) }.buttonStyle(.link).font(.detail)
        }
        .fixedSize(horizontal: false, vertical: true)
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(8)
        .background(.quaternary.opacity(0.5), in: RoundedRectangle(cornerRadius: 6))
    }
}

/// When a request failed last. The feed changes often, so only this line reads it.
private struct LastFailure: View {
    @Environment(AppStore.self) private var store
    let server: CatalogServerRow

    var body: some View {
        if let time = store.requests(store.activity.events, to: server.name).first(where: \.isProblem)?.time {
            Text("Last failed request: \(RequestRow.time(time, seconds: false))").font(.detail).foregroundStyle(.detail)
        }
    }
}
