// SPDX-License-Identifier: MIT
// A button as the unit's own: a dark plate with fine lines. It takes the place of the kit's.
import QtQuick 2.0

Item {
    id: button
    property string label
    property int pixels: 28                 // the size of the label
    property string picture: ""             // instead of the label
    property bool lit: false                // a bar at the left, as on the unit's buttons for what is on
    property bool danger: false             // what cannot be undone: red
    property bool live: true
    property bool alignLeft: false              // the label at the left, cut short with ... when it is long: for a text from a file
    signal tapped()

    width: 160
    height: 72                              // icons/draw.py has a plate for each height: its lines must not be stretched
    opacity: live ? 1 : 0.4

    Image { anchors.fill: parent; smooth: false; source: "pics/plate" + (area.pressed && button.live ? "_down" : "") + button.height + ".png" }
    Rectangle { visible: button.danger || button.lit; x: 8; y: 14; width: 4; height: parent.height - 28; color: button.danger ? "#e04848" : "#ffffff" }
    Text {
        anchors.verticalCenter: parent.verticalCenter
        x: button.alignLeft ? 24 : Math.round((parent.width - width) / 2)
        width: button.alignLeft ? parent.width - 48 : Math.min(implicitWidth, parent.width - 24)
        elide: Text.ElideRight
        visible: button.picture === ""
        text: button.label
        textFormat: Text.PlainText
        color: button.danger ? "#ff9a92" : "#ffffff"
        font.pixelSize: button.pixels
    }
    Image { anchors.centerIn: parent; visible: button.picture !== ""; source: button.picture }
    MouseArea { id: area; anchors.fill: parent; onClicked: if (button.live) button.tapped() }
}
