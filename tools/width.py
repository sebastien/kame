#!/usr/bin/env python3
"""Writes kame/width.blood from the Unicode data of Python: python3 tools/width.py"""
import unicodedata as u
from pathlib import Path

# Signs that are format characters but take a cell.
SHOWN = {0x600, 0x601, 0x602, 0x603, 0x604, 0x605, 0x6DD, 0x70F, 0x890, 0x891, 0x8E2, 0x110BD, 0x110CD}


def wide(c: int) -> bool:
    return u.east_asian_width(chr(c)) in "WF" and not none(c)


def none(c: int) -> bool:
    kind = u.category(chr(c))
    return kind in ("Mn", "Me") or (kind == "Cf" and c not in SHOWN) or 0x1160 <= c <= 0x11FF


def ranges(test) -> list[int]:
    out: list[int] = []
    for c in range(0x300, 0x110000):
        if test(c):
            if out and out[-1] == c - 1:
                out[-1] = c
            else:
                out += [c, c]
    return out


def table(name: str, about: str, r: list[int]) -> str:
    lines = [", ".join(map(str, r[k : k + 16])) for k in range(0, len(r), 16)]
    return f"/// {about}: pairs of first and last.\nconst {name}: [u32; {len(r)}] = [\n    " + ",\n    ".join(lines) + ",\n]\n"


TEXT = f"""// Cells that characters take on a terminal. Written by tools/width.py from
// Unicode {u.unidata_version}. `glyph` in excerpt.blood has the smaller table of the Go
// implementation, whose diagnostics must come out the same.
namespace kame

{table("WIDE", "Characters of two cells", ranges(wide))}
{table("NO_CELL", "Characters that join the one before", ranges(none))}
fn among(ranges: [u32], r: u32) -> bool {{
    let low: u64 = 0
    let high = ranges.len / 2
    while low < high {{
        let k = (low + high) / 2
        if r > ranges[k * 2 + 1] {{ low = k + 1 }} else if r < ranges[k * 2] {{ high = k }} else {{ return true }}
    }}
    false
}}

/// Cells and bytes of the character at `at`, as a terminal shows it.
fn shape(s: [u8], at: u64, column: u64) -> (u64, u64) {{
    if s[at] < 128 {{ return glyph(s, at, column) }}
    let (r, size) = rune_at(s, at)
    if size == 1 || r < 768 {{ return (1, size) }}
    if among(NO_CELL, r) {{ return (0, size) }}
    if among(WIDE, r) {{ return (2, size) }}
    // U+FE0F asks for the picture of a sign, which is wide.
    let end = at + size
    if r >= 8192 && end + 3 <= s.len && s[end] == 239 && s[end + 1] == 184 && s[end + 2] == 143 {{ return (2, size + 3) }}
    (1, size)
}}

/// Cells that `s` takes, without control sequences.
fn cells_of(s: str) -> u64 {{
    let b = std.bytes.of_str(s)
    let n: u64 = 0
    let k: u64 = 0
    while k < b.len() {{
        let g = shape(b, k, n)
        n += g.0
        k += g.1
    }}
    n
}}

/// The start of `s` that fits in `width` cells.
fn fitting_text(s: str, width: u64) -> str {{
    let b = std.bytes.of_str(s)
    let n: u64 = 0
    let k: u64 = 0
    while k < b.len() {{
        let g = shape(b, k, n)
        if n + g.0 > width {{ break }}
        n += g.0
        k += g.1
    }}
    std.text.from_utf8_lossy(b.view_of()[0..k])
}}

test "characters take the cells that a terminal gives them" {{
    assert cells_of("abc") == 3
    // Emoji, among them those of the usual prompts.
    assert cells_of("\\u{{1f4d3}} \\u{{1f4bb}} \\u{{1f9f0}} \\u{{1f422}}") == 11
    assert cells_of("\\u{{1f3df}}\\u{{fe0f}} ") == 3
    assert cells_of("\\u{{2500}}\\u{{2591}}\\u{{25b7}}\\u{{26ec}}\\u{{25cb}}\\u{{2997}}") == 6
    assert cells_of("e\\u{{301}}") == 1
    assert cells_of("\\u{{65e5}}\\u{{672c}}") == 4
    assert fitting_text("a\\u{{1f422}}b", 2) == "a"
    assert fitting_text("a\\u{{1f422}}b", 3) == "a\\u{{1f422}}"
}}
"""

Path(__file__).resolve().parent.parent.joinpath("kame/width.blood").write_text(TEXT)
