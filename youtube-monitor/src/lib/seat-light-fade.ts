/**
 * 席の灯りが、つく・消えるときの [待ち, 長さ]（秒）。
 * 表示（RoomScene.styles.ts）と、取り込みの検査（scripts/import-room-scene.mjs）で共有する。
 */
export const seatLightFade = {
	warm: { on: [0, 1], off: [2.5, 3.5] },
	light: { on: [0.35, 2.65], off: [0, 5] },
} as const
