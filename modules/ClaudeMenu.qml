import QtQuick
import QtQuick.Layouts
import ".."
import "../services" as Svc

// Claude limits as the fifth tab, plus every running agent session. The bar
// widget only appears when something is wrong, and "am I fine?" deserves an
// answer without waiting to be in trouble — so the answer lives where every
// other question already goes: summon the menu, press c, read, Esc. The
// sessions are the part that acts: Enter focuses that agent, in herdr and in
// niri, and / filters them by title or by project. Enter on an account makes
// it the one Claude Code runs on.
Menu {
    id: root
    name: "claude"
    cardWidth: 340

    // A peek should show now, not the last five-minute poll.
    onOpenChanged: if (open) Svc.ClaudeUsage.refresh()

    // A Claude Code session in a bare terminal stamps its title with a spinner
    // glyph — braille or circles while working, ✳ and friends while idle. That
    // prefix is how the window is told apart from every other terminal, and
    // it's stripped here so the row shows a name rather than a stuttering
    // character; the icon carries working-vs-waiting instead. Sessions inside
    // herdr never reach this path: herdr's window has no spinner in its title.
    function session(w) {
        const m = /^([⠀-⣿◐-◓✳✶✻✽·✢]) (.*)/.exec(w.title ?? "");
        return m && { kind: "session", win: w, section: "Windows",
                      title: m[2], busy: Svc.Icons.thinkingPattern.test(m[1]) };
    }

    // herdr's sessions first, one section per herdr workspace named for its
    // project — that's the level you think at — then bare windows, then limits.
    allRows: {
        const out = [];
        for (const g of Svc.Herdr.groups)
            for (const a of g.agents)
                out.push({ kind: "session", agent: a, section: g.ws.label || g.ws.workspace_id,
                           title: a.terminal_title_stripped || a.agent });
        const windows = Object.values(Svc.Niri.windows)
            .map(session).filter(Boolean)
            .sort((a, b) => (b.win.focus_timestamp?.secs ?? 0) - (a.win.focus_timestamp?.secs ?? 0));
        out.push(...windows);
        for (const a of Svc.ClaudeUsage.accounts) {
            out.push({ kind: "account", account: a, section: "Accounts" });
            for (const w of Svc.ClaudeUsage.windowsOf(a))
                out.push({ kind: "bucket", bucket: w, section: "Accounts" });
        }
        out.push({ kind: "add", section: "Accounts" });
        return out;
    }

    // The section rides along so /argo finds the agent by project when its
    // conversation title says something else.
    rowText: row => row.kind === "bucket" ? Svc.ClaudeUsage.bucketName(row.bucket.key)
        : row.kind === "session" ? `${row.title} ${row.section}`
        : row.kind === "account" ? `${row.account.email} ${row.account.plan}`
        : row.kind === "add" ? "Add account"
        : ""
    rowLabel: row => row.kind === "session" ? row.title : rowText(row) || row.kind

    // The buckets are a readout, and a cursor there would promise an action
    // that isn't there.
    selectable: row => row.kind !== "bucket"

    // Focusing is a departure, so the menu closes behind you, same as the
    // media menu's f. Switching stays: the mark moving is the confirmation.
    activateRow: row => {
        if (row.kind === "account" && !row.account.active)
            Svc.ClaudeUsage.use(row.account.id);
        if (row.kind === "add") {
            Svc.ClaudeUsage.addAccount();
            Svc.Menus.close();
        }
        if (row.kind !== "session") return;
        if (row.agent)
            Svc.Herdr.focus(row.agent);
        else
            Svc.Niri.focusWindow(row.win.id);
        Svc.Menus.close();
    }

    // J/K (or shift-arrows) carry an account up and down the list.
    handleKey: event => {
        const row = root.rows[root.selected];
        if (root.searching || row?.kind !== "account" || !(event.modifiers & Qt.ShiftModifier)) return false;
        const delta = event.key === Qt.Key_J || event.key === Qt.Key_Down ? 1
            : event.key === Qt.Key_K || event.key === Qt.Key_Up ? -1 : 0;
        if (delta === 0) return false;
        Svc.ClaudeUsage.move(row.account.id, delta);
        root.selected = root.rows.findIndex(r => r.account?.id === row.account.id);
        return true;
    }

    delegate: ClaudeRow {
        required property var modelData
        required property int index

        Layout.fillWidth: true
        row: modelData
        active: index === root.selected && root.selectable(modelData)
        onHovered: root.selected = index
        onClicked: { root.selected = index; root.activate(); }

        heading: index === 0
            || root.rows[index - 1].section !== modelData.section
                ? modelData.section : ""
    }
}
