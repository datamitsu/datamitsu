import {
  stripCSI,
  terminalLineWidth,
  terminalTextHasVisibleOutput,
  terminalTextMaxLineWidth,
} from "./terminal-width.ts";

function check(condition: boolean, message: string): void {
  if (!condition) throw new Error(message);
}

check(
  terminalLineWidth(`${"a".repeat(103)}\t${"b".repeat(8)}`) === 112,
  "8-column tab stop should make this line exactly 112 columns",
);
check(
  terminalLineWidth(`${"a".repeat(103)}${String.fromCharCode(9)}${"b".repeat(9)}`) === 113,
  "line longer than 112 columns must fail the capture width gate",
);
check(
  terminalLineWidth(`${"a".repeat(111)}${String.fromCharCode(0xff_76)}`) === 112,
  "half-width Katakana must occupy one terminal column",
);
check(
  terminalLineWidth(`${"a".repeat(111)}${String.fromCharCode(0x23_1a)}`) === 113,
  "wide watch glyph must occupy two terminal columns",
);
check(
  terminalLineWidth(String.fromCodePoint(0x1_f4_69, 0x20_0d, 0x1_f4_bb)) === 2,
  "joined emoji must occupy the width of one grapheme",
);
check(
  terminalLineWidth(stripCSI("\u{1B}[1m界 wide\u{1B}[0m")) === 7,
  "CSI style codes must not consume terminal columns",
);
check(
  terminalTextMaxLineWidth(
    "long line" + String.fromCharCode(13) + "short" + String.fromCharCode(10) + "end",
  ) === 9,
  "carriage-return redraws and newline-separated rows must use terminal widths",
);
check(
  terminalTextMaxLineWidth(String.fromCharCode(27) + "[112GAB") === 113,
  "absolute cursor positioning must count columns before printed text",
);
check(
  terminalTextMaxLineWidth("a".repeat(110) + String.fromCharCode(10) + "abc") === 113,
  "bare line feeds must preserve the horizontal cursor column",
);
check(
  !terminalTextHasVisibleOutput(String.fromCharCode(27) + "[10C") &&
    !terminalTextHasVisibleOutput(String.fromCharCode(9)),
  "cursor movement and tabs do not count as visible output",
);
