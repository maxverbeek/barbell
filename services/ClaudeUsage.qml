pragma Singleton
import QtQuick
import Quickshell
import Quickshell.Io

// Claude Code's rate-limit state, from the OAuth usage endpoint. It reports
// every bucket — the 5h session window, the weekly all-models window, and the
// scoped (Fable) weekly that never appears anywhere else — so one poll is the
// whole picture, live session or not. The statusline-dump file this used to
// watch is gone: it was only as fresh as the last render, which made a closed
// laptop indistinguishable from a live quota.
//
// Freshness is still part of the contract: a poll that stops answering (no
// network, expired token) leaves numbers that look current. `stale` flips
// after three missed polls; readers grey out rather than lie.
Singleton {
    id: root

    // The account Claude Code is running on; the bar only warns about this one.
    readonly property var active: accounts.find(a => a.active) ?? null
    readonly property double apiSeen: active?.fetchedAt ?? 0

    readonly property bool known: apiSeen > 0
    readonly property bool stale: !known || (now > 0 && now - apiSeen > 900000)

    readonly property var windows: windowsOf(active)

    // All buckets the endpoint reports, oldest shape first: session (5h),
    // weekly_all (7d), then scoped ones keyed by their model display name. A
    // window that has reset since the poll is empty again, which is what keeps
    // a parked account's old numbers right.
    function windowsOf(account) {
        return (account?.buckets ?? [])
            .map(w => w.resetsAt > 0 && w.resetsAt < now ? Object.assign({}, w, { used: 0, resetsAt: 0 }) : w)
            .map(w => Object.assign({}, w, { projected: projectedAt(w) }));
    }

    // What linear burn says the bucket hits by reset. 40% used with the week
    // 80% gone projects to 50 — fine; 40% used two days in projects to 140 —
    // cooked. This is the number that makes "is that a lot?" answerable, since
    // a percentage means nothing without knowing how much window is left. At
    // the end of a window it converges to the plain used%, so it works as the
    // single risk measure.
    function projectedAt(w) {
        const len = w.group === "session" ? 5 * 3600000 : 7 * 86400000;
        const elapsed = 1 - Math.max(0, w.resetsAt - now) / len;
        // A freshly reset window divides by nearly zero and screams over
        // nothing; below 5% elapsed the pace isn't information yet.
        return elapsed >= 0.05 ? w.used / elapsed : w.used;
    }

    Timer {
        // Weekly buckets move slowly; five minutes is generous.
        interval: 300000
        running: true
        repeat: true
        triggeredOnStart: true
        onTriggered: root.refresh()
    }

    // Every signed-in account, the active one marked. claude-accounts owns the
    // logins and has lapsed ones renewed; tokens never pass through here. It also writes the active
    // account's response to claude-usage-limits.json, so the Claude Code
    // statusline can read it instead of being a second poller.
    property var accounts: []

    Process {
        id: fetch
        command: ["claude-accounts", "poll"]
        stdout: StdioCollector { onStreamFinished: root.ingest(text) }
    }

    Process {
        id: switcher
        stdout: StdioCollector { onStreamFinished: root.ingest(text) }
        stderr: StdioCollector {
            onStreamFinished: if (text.trim() !== "")
                Quickshell.execDetached(["notify-send", "Claude accounts",
                                         text.trim().split("\n").pop()])
        }
    }

    Process {
        id: adder
        command: ["foot", "--title=Add Claude account", "claude-accounts", "add"]
        onExited: { root.lastAttempt = 0; root.refresh(); }
    }

    function use(id) {
        if (switcher.running) return;
        switcher.command = ["claude-accounts", "use", id];
        switcher.running = true;
    }

    // Reorders here first so the menu's cursor can follow at once; the helper
    // saves it and answers with the same order.
    function move(id, delta) {
        const from = accounts.findIndex(a => a.id === id), to = from + delta;
        if (switcher.running || from < 0 || to < 0 || to >= accounts.length) return;
        const next = accounts.slice();
        [next[from], next[to]] = [next[to], next[from]];
        accounts = next;
        switcher.command = ["claude-accounts", "move", id, delta < 0 ? "up" : "down"];
        switcher.running = true;
    }

    function addAccount() { adder.running = true; }

    function ingest(raw) {
        try {
            accounts = JSON.parse(raw).map(a => Object.assign({}, a, { buckets: a.limits.map(l => ({
                key: l.scope ? (l.scope.model?.display_name ?? l.kind) : l.kind,
                group: l.group ?? "weekly",
                used: l.percent ?? 0,
                resetsAt: Date.parse(l.resets_at) || 0
            })) }));
        } catch (e) {
            // The helper failed or was cut short: keep what we had.
        }
    }

    // The bucket most likely to actually stop you — highest projected, not
    // highest used. 16% of the week burned in half a day outranks a 5h window
    // at 40% that resets before it matters.
    readonly property var riskiest:
        windows.reduce((a, b) => b.projected > a.projected ? b : a,
                       ({ key: "", used: 0, projected: 0, resetsAt: 0 }))

    // Ticks so the countdown and the staleness check stay honest without every
    // reader running its own timer. A minute is plenty for a 5-hour window.
    property double now: 0
    Timer {
        running: true
        interval: 30000
        repeat: true
        triggeredOnStart: true
        onTriggered: root.now = Date.now()
    }

    // The peek card and the widget tooltip both name buckets; one map.
    function bucketName(key) {
        return ({ session: "5h", weekly_all: "7d" })[key] ?? key;
    }

    // The claude menu calls this on open, so a peek shows now rather than the
    // last five-minute poll. Throttled: the usage endpoint 429s under
    // enthusiasm (a day of bar restarts and menu opens earned a block), and a
    // menu reopened three times in a minute doesn't need three fetches.
    property double lastAttempt: 0
    function refresh() {
        if (Date.now() - lastAttempt < 60000) return;
        lastAttempt = Date.now();
        fetch.running = true;
    }

    // Rounded to whole minutes; a to-the-second countdown on a quota is noise.
    function untilReset(epochMs) {
        if (epochMs <= 0 || now <= 0) return "";
        const mins = Math.round((epochMs - now) / 60000);
        if (mins <= 0) return "now";
        if (mins < 60) return `${mins}m`;
        const h = Math.floor(mins / 60);
        // Weekly windows reset days out; "125h54m" is a subtraction problem,
        // not an answer.
        if (h >= 48) return `${Math.round(h / 24)}d`;
        return mins % 60 === 0 ? `${h}h` : `${h}h${mins % 60}m`;
    }
}
