import QtQuick
import Quickshell.Widgets
import ".."
import "../services" as Svc

// An account with its switch button, the row that adds one, one rate-limit
// bucket (name, fill bar, the figures), or one agent session:
// its mark, its title, its state. A session comes from herdr (`agent`, with
// herdr's status) or from a bare terminal window (`win`, with working/idle read
// off the title). The notch on a bucket's bar is where the window's clock
// stands — fill left of the notch means under pace, past it means on course to
// run out. The gap between them is the whole story, which is more than the two
// numbers say on their own.
Item {
    id: root

    required property var row
    property bool active: false
    property string heading: ""

    signal hovered()
    signal clicked()

    readonly property var account: row.kind === "account" ? row.account : null
    readonly property bool wide: row.kind !== "bucket"
    readonly property bool isSession: row.kind === "session"
    readonly property var agent: isSession ? row.agent ?? null : null
    readonly property var bucket: row.kind === "bucket" ? row.bucket : null

    readonly property string status: agent ? agent.agent_status : row.busy ? "working" : "idle"
    readonly property string mark: agent ? Svc.Icons.agentIcon(agent.agent, status) : Svc.Icons.claudeIcon(row.win)

    // Same lines the bar widget draws with: on pace to run out is warn,
    // running out well before reset (or nearly full) is bad. For a session the
    // two states that want you carry the same two colours the pill's dot does.
    readonly property color tone: bucket
        ? (bucket.used >= 90 || bucket.projected >= 150 ? Theme.bad
           : bucket.used >= 70 || bucket.projected >= 100 ? Theme.warn
           : Theme.accent)
        : status === "blocked" ? Theme.warn
        : status === "done" ? Theme.good
        : Theme.fgFaint

    implicitHeight: (heading !== "" ? label.implicitHeight + 8 : 0) + 28

    Text {
        id: label
        visible: root.heading !== ""
        text: root.heading
        color: Theme.fgFaint
        font { family: Theme.font; pixelSize: 10; weight: Font.DemiBold; letterSpacing: 0.6 }
        anchors { left: parent.left; leftMargin: 6; top: parent.top; topMargin: 3 }
    }

    Rectangle {
        anchors { left: parent.left; right: parent.right; bottom: parent.bottom }
        height: 28
        radius: 6
        color: root.active ? Theme.islandActive : "transparent"

        // The same mark the bar draws: the spinner frames while the session is
        // working, the resting mark otherwise. A resting agent is dimmed so
        // "idle" reads as idle at a glance.
        IconImage {
            id: glyph
            visible: root.isSession
            source: root.isSession ? Svc.Icons.resolve(root.mark) : ""
            implicitSize: 14
            opacity: root.status === "working" || root.status === "blocked" || root.status === "done" ? 1 : 0.55
            anchors { left: parent.left; leftMargin: 6; verticalCenter: parent.verticalCenter }
        }

        Text {
            id: name
            text: root.row.kind === "add" ? "+ Add account"
                : root.account ? [root.account.email, root.account.plan].filter(Boolean).join(" · ")
                : root.isSession ? root.row.title
                : Svc.ClaudeUsage.bucketName(root.bucket.key)
            color: root.row.kind === "add" || root.account?.active === false ? Theme.fgDim : Theme.fg
            font { family: Theme.font; pixelSize: 12 }
            // Most rows are a name plus a state word; a bucket row leaves room
            // for the bar between name and figures.
            width: root.wide ? parent.width - (root.isSession ? 28 : 8) - figures.width - 18 : 48
            elide: Text.ElideRight
            anchors {
                left: root.isSession ? glyph.right : parent.left
                leftMargin: 6
                verticalCenter: parent.verticalCenter
            }
        }

        Rectangle {
            id: track
            visible: root.bucket !== null
            anchors { left: name.right; right: figures.left; rightMargin: 10
                      verticalCenter: parent.verticalCenter }
            height: 4
            radius: 2
            color: Theme.track

            Rectangle {
                width: parent.width * Math.min(1, (root.bucket?.used ?? 0) / 100)
                height: parent.height
                radius: parent.radius
                color: root.tone
            }

            Rectangle {
                visible: root.bucket && root.bucket.projected !== root.bucket.used
                x: parent.width * Math.min(1,
                       (root.bucket?.used ?? 0) / Math.max(1, root.bucket?.projected ?? 1))
                   - width / 2
                width: 2
                height: 8
                radius: 1
                anchors.verticalCenter: parent.verticalCenter
                color: Theme.fgFaint
            }
        }

        Text {
            id: figures
            text: root.bucket
                ? [`${Math.round(root.bucket.used)}%`, Svc.ClaudeUsage.untilReset(root.bucket.resetsAt)]
                    .filter(Boolean).join("  ·  ")
                : root.isSession ? root.status
                : root.account?.active ? "in use"
                : root.account?.expired ? "expired" : ""
            color: root.account ? (root.account.active ? Theme.good : Theme.warn)
                : root.tone === Theme.accent || root.tone === Theme.fgFaint ? Theme.fgDim : root.tone
            font { family: Theme.font; pixelSize: 11 }
            // Fixed width, right-aligned: "3h12m" and "5d" are different sizes,
            // and natural width would let each row's countdown decide where the
            // track ends — bars that stop in three different places.
            width: 84
            horizontalAlignment: Text.AlignRight
            anchors { right: parent.right; rightMargin: 8; verticalCenter: parent.verticalCenter }
        }

        Rectangle {
            visible: root.account !== null && !root.account.active && !root.account.expired
            anchors { right: parent.right; rightMargin: 6; verticalCenter: parent.verticalCenter }
            width: action.implicitWidth + 14
            height: 20
            radius: 5
            color: "transparent"
            border { width: 1; color: root.active ? Theme.accent : Theme.border }

            Text {
                id: action
                anchors.centerIn: parent
                text: "switch"
                color: root.active ? Theme.accent : Theme.fgDim
                font { family: Theme.font; pixelSize: 11 }
            }
        }

        MouseArea {
            anchors.fill: parent
            hoverEnabled: true
            enabled: root.wide
            onEntered: root.hovered()
            onClicked: root.clicked()
        }
    }
}
