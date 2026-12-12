/**
 * Ice sheet palette. There is exactly one alarm colour: never introduce another red.
 */
export const ice = {
  background: '#F4F8FB',
  surface: '#FFFFFF',
  iceFill: '#D8E9F3',
  iceEdge: '#9CC4DA',
  ink: '#0F2733',
  muted: '#5C7B8A',
  alarm: '#D9452B',
  good: '#2E7D6B',
} as const

export type IcePalette = typeof ice
