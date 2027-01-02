// SPDX-License-Identifier: MIT
// SensusLLM. The unit has Qt 5.1: QtQuick 2.0 and ES5 JavaScript only, no QtQuick.Controls.
// The window covers the whole screen and is see-through; the kit's host/tile.cpp says which part of it is ours.
// How it looks: kit/docs/design.md.
import QtQuick 2.0

Item {
    id: root
    width: 768
    height: 1024

    // set by the host
    property int placeX: 0
    property int placeY: 0
    property int placeWidth: 0
    property int placeHeight: 0
    property int banner: 0                  // the height above the place where the unit takes the touches: room for a title
    property int full: 0
    signal wantsFullScreen()

    // what the page tells the program (host/page.def)
    signal tested()
    signal asked(int number)
    signal loaded()
    signal chosen(int yes)
    signal talked()
    signal stopped()                        // while Talk listens: send it now; while it speaks: quiet
    // what the program tells the page
    property int configured: 0              // a server and a token are set
    property string server: ""
    property string questions: ""           // one a line
    property int busy: 0                    // 0 nothing, 1 the test, 2 a question, 3 the USB stick, 4 Talk
    property int talk: 0                    // while Talk runs: 1 listening, 2 waiting for the answer, 3 speaking
    property string heard: ""               // what the server heard
    property string progress: ""            // what the job says, a line each
    property string answer: ""
    property int pending: 0                 // a server from a stick waits for a yes
    property string pendingServer: ""

    property var questionList: questions === "" ? [] : questions.split("\n")
    property int seconds: 0
    property int margin: 24
    Timer { interval: 1000; repeat: true; running: root.busy > 0; onTriggered: root.seconds += 1 }
    onBusyChanged: seconds = 0
    onTalkChanged: seconds = 0

    Rectangle {
        x: root.placeX; y: root.placeY - root.banner
        width: root.placeWidth; height: root.banner
        visible: root.banner > 0
        // as the unit's own tiles: fine lines under a light edge
        gradient: Gradient { GradientStop { position: 0; color: "#1b1b1b" } GradientStop { position: 0.6; color: "#0a0a0a" } }
        Image { anchors.fill: parent; source: "pics/shade.png"; fillMode: Image.Tile }
        Rectangle { width: parent.width; height: 1; color: "#3d3d3d" }
        Image { id: logo; x: 32; anchors.verticalCenter: parent.verticalCenter; source: "logo.png" }
        Text {
            anchors.left: logo.right; anchors.leftMargin: 26; anchors.verticalCenter: logo.verticalCenter
            text: "SensusLLM"; color: "#ffffff"; font.pixelSize: 36
        }
    }

    Rectangle {
        id: place
        x: root.placeX; y: root.placeY
        width: root.placeWidth; height: root.placeHeight
        color: "#000000"
        clip: true
        Image { anchors.fill: parent; source: "pics/lines.png"; fillMode: Image.Tile; smooth: false }

        Text {
            id: where
            objectName: "where"
            x: root.margin; y: 14
            width: parent.width - 2 * root.margin - (root.full ? 0 : 96)
            text: root.configured ? "Server: " + root.server : "Needs your own sensusLLM server: github.com/paveurba/sensusLLM. Then put sensusllm.conf with its token on a USB stick and tap Load from USB."
            textFormat: Text.PlainText
            color: root.configured ? "#739fbf" : "#959595"
            font.pixelSize: 24
            wrapMode: Text.Wrap
            maximumLineCount: root.configured ? 2 : 3
            elide: Text.ElideRight
        }
        Row {
            id: tools
            x: root.margin; y: Math.round(where.y + where.height + 12)
            spacing: 10
            Button { objectName: "test"; width: 180; label: root.busy === 1 ? "Testing" : "Test"; lit: root.busy === 1; live: root.configured && !root.busy && !root.pending; onTapped: root.tested() }
            Button { objectName: "load"; width: 260; label: "Load from USB"; lit: root.busy === 3; live: !root.busy && !root.pending; onTapped: root.loaded() }
        }
        Button {
            id: talkButton
            objectName: "talk"
            x: root.margin; y: Math.round(tools.y + tools.height + 10)
            width: parent.width - 2 * root.margin
            visible: root.configured
            label: root.talk === 1 ? "Listening: tap when done" : root.talk === 2 ? "Thinking" : root.talk === 3 ? "Speaking: tap for quiet" : "Talk"
            lit: root.busy === 4
            live: root.busy === 4 ? root.talk !== 2 : !root.busy && !root.pending
            onTapped: root.busy === 4 ? root.stopped() : root.talked()
        }
        Column {
            id: asks
            objectName: "asks"
            x: root.margin; y: Math.round((root.configured ? talkButton.y + talkButton.height : tools.y + tools.height) + 10)
            width: parent.width - 2 * root.margin
            spacing: 10
            Repeater {
                model: root.configured ? (root.full ? root.questionList.length : Math.min(1, root.questionList.length)) : 0
                Button {
                    objectName: "ask" + index
                    width: asks.width
                    label: root.questionList[index]
                    alignLeft: true
                    lit: root.busy === 2
                    live: !root.busy && !root.pending
                    onTapped: root.asked(index)
                }
            }
        }
        Flickable {
            id: out
            x: root.margin; y: Math.round(asks.y + asks.height + 14)
            width: parent.width - 2 * root.margin; height: Math.max(0, parent.height - y - 12)
            contentHeight: said.height
            clip: true
            flickableDirection: Flickable.VerticalFlick
            Column {
                id: said
                width: out.width
                spacing: 12
                Text {
                    objectName: "working"
                    width: parent.width
                    visible: root.busy > 0
                    text: root.busy === 4 ? (root.talk === 1 ? "Speak now, " + root.seconds + " s" : root.talk === 2 ? "Waiting for the answer, " + root.seconds + " s" : "Reading the answer aloud")
                        : (root.busy === 2 ? "Waiting for the answer" : root.busy === 3 ? "Reading the stick" : "Testing") + ", " + root.seconds + " s"
                    color: "#8ab8da"; font.pixelSize: 24
                }
                Text {
                    objectName: "heard"
                    width: parent.width
                    visible: text !== ""
                    text: root.heard
                    textFormat: Text.PlainText
                    wrapMode: Text.Wrap
                    color: "#739fbf"; font.pixelSize: 26
                }
                Text {
                    objectName: "answer"
                    width: parent.width
                    visible: text !== ""
                    text: root.answer
                    textFormat: Text.PlainText
                    wrapMode: Text.Wrap
                    color: "#ffffff"; font.pixelSize: 28
                }
                Text {
                    objectName: "progress"
                    width: parent.width
                    text: root.progress
                    textFormat: Text.PlainText
                    wrapMode: Text.Wrap
                    color: "#959595"; font.pixelSize: 22
                }
            }
        }
        Button {
            objectName: "fullScreen"
            x: parent.width - width - 24; y: 12
            width: 84
            visible: !root.full
            picture: "pics/full.png"
            onTapped: root.wantsFullScreen()
        }

        // a server from a stick gets the questions and the token: it is taken only with a yes
        Rectangle {
            objectName: "ask-server"
            anchors.fill: parent
            visible: root.pending
            color: "#d0000000"
            MouseArea { anchors.fill: parent }
            Rectangle {
                x: root.margin; width: parent.width - 2 * root.margin
                y: Math.round((parent.height - height) / 2); height: 250
                gradient: Gradient { GradientStop { position: 0; color: "#2c2c2c" } GradientStop { position: 1; color: "#141414" } }
                border.color: "#484848"
                Text {
                    x: 24; y: 20; width: parent.width - 48
                    text: "Use this server? It gets your questions and the token."
                    color: "#ffffff"; font.pixelSize: 28; wrapMode: Text.Wrap
                }
                Text {
                    objectName: "pendingServer"
                    x: 24; y: 100; width: parent.width - 48
                    text: root.pendingServer
                    textFormat: Text.PlainText
                    color: "#739fbf"; font.pixelSize: 28; elide: Text.ElideRight
                }
                Row {
                    x: 24; y: parent.height - 72 - 20
                    spacing: 20
                    Button { objectName: "use"; width: 200; label: "Use it"; onTapped: root.chosen(1) }
                    Button { objectName: "cancel"; width: 200; label: "Cancel"; onTapped: root.chosen(0) }
                }
            }
        }
    }
}
