const escape = String.fromCharCode(27);

export function stripCSI(value: string): string {
  let output = "";
  for (let i = 0; i < value.length;) {
    if (value[i] === escape && value[i + 1] === "[") {
      i += 2;
      while (i < value.length) {
        const code = value.charCodeAt(i++);
        if (code >= 0x40 && code <= 0x7e) break;
      }
      continue;
    }
    output += value[i++];
  }
  return output;
}

export function terminalLineWidth(line: string): number {
  let width = 0;
  let joinNextEmoji = false;
  for (const char of line) {
    const code = char.codePointAt(0)!;
    if (code === 0x09) {
      width += 8 - (width % 8);
      joinNextEmoji = false;
      continue;
    }
    if (code === 0x20_0d) {
      joinNextEmoji = true;
      continue;
    }
    if (isCombiningCharacter(code)) continue;
    if (joinNextEmoji && isEmojiCode(code)) {
      joinNextEmoji = false;
      continue;
    }
    joinNextEmoji = false;
    if (code < 0x20 || (code >= 0x7f && code < 0xa0)) continue;
    width += isWideCharacter(code) ? 2 : 1;
  }
  return width;
}

export function terminalTextHasVisibleOutput(value: string): boolean {
  for (let index = 0; index < value.length;) {
    const code = value.charCodeAt(index);
    if (code === 0x1b && value[index + 1] === "[") {
      index += 2;
      while (index < value.length) {
        const final = value.charCodeAt(index);
        index++;
        if (final >= 0x40 && final <= 0x7e) break;
      }
      continue;
    }
    if (code === 0x1b && value[index + 1] === "]") {
      index += 2;
      while (index < value.length) {
        if (value.charCodeAt(index) === 0x07) {
          index++;
          break;
        }
        if (value.charCodeAt(index) === 0x1b && value.charCodeAt(index + 1) === 0x5c) {
          index += 2;
          break;
        }
        index++;
      }
      continue;
    }
    if (code < 0x20 || (code >= 0x7f && code < 0xa0)) {
      index++;
      continue;
    }
    const rune = value.codePointAt(index)!;
    const size = rune > 0xff_ff ? 2 : 1;
    if (!isCombiningCharacter(rune) && String.fromCodePoint(rune).trim().length > 0) return true;
    index += size;
  }
  return false;
}

export function terminalTextMaxLineWidth(value: string): number {
  let maxWidth = 0;
  let column = 0;
  let lineMax = 0;
  let savedColumn = 0;
  let joinNextEmoji = false;
  for (let index = 0; index < value.length;) {
    const code = value.charCodeAt(index);
    if (code === 0x1b && value[index + 1] === "[") {
      let end = index + 2;
      while (end < value.length && (value.charCodeAt(end) < 0x40 || value.charCodeAt(end) > 0x7e))
        end++;
      const final = value[end] ?? "";
      const parameters = value
        .slice(index + 2, end)
        .split(";")
        .map((parameter) => Number.parseInt(parameter, 10));
      const first = Number.isFinite(parameters[0]) ? parameters[0]! : 1;
      switch (final) {
        case "`":
        case "G": {
          column = Math.max(0, first - 1);

          break;
        }
        case "C": {
          column += first;

          break;
        }
        case "D": {
          column = Math.max(0, column - first);

          break;
        }
        case "E":
        case "F": {
          maxWidth = Math.max(maxWidth, lineMax, column);
          column = 0;
          lineMax = 0;

          break;
        }
        case "f":
        case "H": {
          const target = Number.isFinite(parameters[1]) ? parameters[1]! : 1;
          column = Math.max(0, target - 1);

          break;
        }
        case "s": {
          savedColumn = column;

          break;
        }
        case "u": {
          column = savedColumn;

          break;
        }
        // No default
      }
      lineMax = Math.max(lineMax, column);
      index = end < value.length ? end + 1 : value.length;
      continue;
    }
    if (code === 0x1b && value[index + 1] === "]") {
      index += 2;
      while (index < value.length) {
        if (value.charCodeAt(index) === 0x07) {
          index++;
          break;
        }
        if (value.charCodeAt(index) === 0x1b && value.charCodeAt(index + 1) === 0x5c) {
          index += 2;
          break;
        }
        index++;
      }
      continue;
    }
    if (code === 0x0d) {
      column = 0;
      index++;
      continue;
    }
    if (code === 0x0a) {
      maxWidth = Math.max(maxWidth, lineMax, column);
      lineMax = column;
      index++;
      continue;
    }
    if (code === 0x09) {
      column += 8 - (column % 8);
      lineMax = Math.max(lineMax, column);
      joinNextEmoji = false;
      index++;
      continue;
    }
    const rune = value.codePointAt(index)!;
    const size = rune > 0xff_ff ? 2 : 1;
    if (rune < 0x20 || (rune >= 0x7f && rune < 0xa0)) {
      index += size;
      continue;
    }
    if (rune === 0x20_0d) {
      joinNextEmoji = true;
      index += size;
      continue;
    }
    if (isCombiningCharacter(rune)) {
      index += size;
      continue;
    }
    if (joinNextEmoji && isEmojiCode(rune)) {
      joinNextEmoji = false;
      index += size;
      continue;
    }
    joinNextEmoji = false;
    column += isWideCharacter(rune) ? 2 : 1;
    lineMax = Math.max(lineMax, column);
    index += size;
  }
  return Math.max(maxWidth, lineMax, column);
}

function isCombiningCharacter(code: number): boolean {
  return (
    (code >= 0x3_00 && code <= 0x3_6f) ||
    (code >= 0x1a_b0 && code <= 0x1a_ff) ||
    (code >= 0x1d_c0 && code <= 0x1d_ff) ||
    (code >= 0x20_d0 && code <= 0x20_ff) ||
    (code >= 0xfe_00 && code <= 0xfe_0f) ||
    (code >= 0xfe_20 && code <= 0xfe_2f) ||
    (code >= 0xe_01_00 && code <= 0xe_01_ef) ||
    code === 0x20_0d
  );
}

function isEmojiCode(code: number): boolean {
  return (code >= 0x1_f0_00 && code <= 0x1_fa_ff) || (code >= 0x26_00 && code <= 0x27_bf);
}

function isWideCharacter(code: number): boolean {
  return (
    (code >= 0x11_00 && code <= 0x11_5f) ||
    (code >= 0x23_1a && code <= 0x23_1b) ||
    code === 0x23_29 ||
    code === 0x23_2a ||
    (code >= 0x2e_80 && code <= 0xa4_cf) ||
    (code >= 0xac_00 && code <= 0xd7_a3) ||
    (code >= 0xf9_00 && code <= 0xfa_ff) ||
    (code >= 0xfe_10 && code <= 0xfe_6f) ||
    (code >= 0xff_01 && code <= 0xff_60) ||
    (code >= 0xff_e0 && code <= 0xff_e6) ||
    (code >= 0x1_f3_00 && code <= 0x1_fa_ff) ||
    (code >= 0x2_00_00 && code <= 0x3_ff_fd)
  );
}
