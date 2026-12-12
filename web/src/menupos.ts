// Where a dropdown menu goes on the screen, next to the button that opened it.

type Box = { top: number; bottom: number; left: number; right: number }
type Size = { width: number; height: number }

const GAP = 4 // between the button and the menu
const EDGE = 8 // kept clear at the screen's edges

/**
 * Below the button, or above it when it doesn't fit below and there's more
 * room above (a button near the bottom of a phone screen). Its right edge lines
 * up with the button's, unless that would run off the left of the screen. It
 * scrolls when it's taller than the room it has.
 */
export function menuPosition(button: Box, menu: Size, screen: Size): { top?: number; bottom?: number; left: number; maxHeight: number } {
  const below = screen.height - button.bottom - GAP - EDGE
  const above = button.top - GAP - EDGE
  const cap = Math.round(screen.height * 0.7)
  let left = button.right - menu.width
  if (left < EDGE) left = Math.max(EDGE, button.left)
  left = Math.max(EDGE, Math.min(left, screen.width - EDGE - menu.width))
  if (menu.height <= below || below >= above) return { top: button.bottom + GAP, left, maxHeight: Math.max(0, Math.min(below, cap)) }
  return { bottom: screen.height - button.top + GAP, left, maxHeight: Math.min(above, cap) }
}
