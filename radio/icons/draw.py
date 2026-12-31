#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""icons/src/*.svg -> qml/pics/*.png, and icon.svg -> the package's four pictures and the logo.
The surfaces of the page too: qml/pics/{plate72,lines,...}.png, narrow pictures that the page draws as wide as it needs.

  uv run --no-project --python 3.13 --with PySide6-Essentials icons/draw.py      in the app's folder, after a change to a drawing"""
import os
from pathlib import Path
os.environ['QT_QPA_PLATFORM'] = 'offscreen'
from PySide6.QtCore import QRectF, Qt
from PySide6.QtGui import QColor, QGuiApplication, QImage, QPainter
from PySide6.QtSvg import QSvgRenderer

(Path(__file__).resolve().parents[1] / 'qml/pics').mkdir(exist_ok=True)
app, here = QGuiApplication([]), Path(__file__).resolve().parent


def draw(svg, to, size, inner=None):
    im = QImage(size, size, QImage.Format_ARGB32)
    im.fill(Qt.transparent)
    at = (size - (inner or size)) / 2
    p = QPainter(im)
    QSvgRenderer(str(here / 'src' / f'{svg}.svg')).render(p, QRectF(at, at, inner or size, inner or size))
    p.end()
    im.save(str(to))


for f in (here / 'src').glob('*.svg'):
    if f.stem != 'icon': draw(f.stem, here.parent / f'qml/pics/{f.stem}.png', QSvgRenderer(str(f)).defaultSize().width())
for name, inner, size in (('app_pane', 62, 84), ('icon', 62, 84), ('mini', 60, 80), ('tile', 126, 176)): draw('icon', here / f'{name}.png', size, inner)
draw('icon', here.parent / 'qml/logo.png', 84)


# The unit draws its surfaces with fine lines, each second one a little lighter, under a light edge that fades downwards. So a picture is as high as what it is
# for, and only its width may be stretched
def lines(name, h, line):
    im = QImage(4, h, QImage.Format_RGB32)
    for y in range(h):
        c = line(y)
        for x in range(4): im.setPixelColor(x, y, QColor(*(c if isinstance(c, tuple) else (round(c),) * 3)))
    im.save(str(here.parent / f'qml/pics/{name}.png'))


def fade(y, over, a, b): return a + (b - a) * min(1, y / over)


lines('lines', 4, lambda y: 10 if y % 2 else 0)
for h in (72, 110):                                       # buttons
    for name, up in (('plate', 0), ('plate_down', 34)):
        lines(f'{name}{h}', h, lambda y: 72 + up if y == 0 else 28 if y == h - 1 else (fade(y, h * 0.7, 48, 14) if y % 2 else fade(y, h * 0.7, 38, 4)) + up)
for h in (80,):                                           # rows of a list, for when the app has one
    lines(f'row{h}', h, lambda y: 30 if y == 0 else 0 if y == h - 1 else 24 if y % 2 else 15)
shade = QImage(4, 4, QImage.Format_ARGB32)                  # the lines over something else: each second one darker
for y in range(4):
    for x in range(4): shade.setPixelColor(x, y, QColor(0, 0, 0, 0 if y % 2 else 90))
shade.save(str(here.parent / 'qml/pics/shade.png'))
