/** Which layout to use and how tiles are arranged. Pure. */

/** Phone under 600px, otherwise tablet/laptop ("wide"), unless the TV layout was chosen. */
export function chooseMode(width, tvChosen) {
  if (tvChosen) return 'tv';
  return width < 600 ? 'phone' : 'wide';
}

/**
 * Reads the TV choice from the address and from what this device remembers: "?tv=1" turns it on and is remembered,
 * "?tv=0" turns it off and forgets it. Returns {tv, remember} where remember is "1", "0" (forget) or null (no change).
 */
export function tvChoice(search, remembered) {
  const v = new URLSearchParams(search || '').get('tv');
  if (v === '1') return { tv: true, remember: '1' };
  if (v === '0') return { tv: false, remember: '0' };
  return { tv: remembered === '1', remember: null };
}

/** Whether to offer the TV layout: once, when the first input is an arrow key on a screen at least 960px wide. */
export function shouldOfferTv({ firstInput, isArrow, width, offered, mode }) {
  return firstInput && isArrow && width >= 960 && !offered && mode !== 'tv';
}

/**
 * The TV arrangement for a number of cameras: "one" full, "two" side by side, "three" one large and two small,
 * "four" 2x2, "six" 3x2 (five or six cameras), "nine" 3x3 (seven to nine) and "sixteen" 4x4 (ten or more). The
 * large slot is always the first camera in order.
 */
export function tvArrangement(count) {
  if (count <= 1) return 'one';
  if (count === 2) return 'two';
  if (count === 3) return 'three';
  if (count === 4) return 'four';
  if (count <= 6) return 'six';
  return count <= 9 ? 'nine' : 'sixteen';
}

/** Tile size per slot on the TV: the large slot of "one" and "three" is "l", the rest "m". */
export function tvTileSize(arrangement, index) {
  if (arrangement === 'one') return 'l';
  if (arrangement === 'three') return index === 0 ? 'l' : 'm';
  if (arrangement === 'two') return 'l';
  return 'm';
}

/**
 * Columns of tiles on a tablet or laptop: one camera alone, three cameras in one row of three, otherwise two (three
 * for five to nine, four for ten or more).
 */
export function wideColumns(count) {
  if (count === 1) return 1;
  if (count >= 10) return 4;
  if (count === 3 || count >= 5) return 3;
  return 2;
}

/**
 * Whether the tiles are so small (many cameras on one screen) that an offline tile shows only its word and its
 * button, without the icon and the time it was last seen. A phone always shows one column of full-size tiles.
 */
export function compactTiles(mode, count) {
  if (mode === 'phone') return false;
  if (mode === 'tv') return count >= 7;
  return wideColumns(count) >= 4;
}
