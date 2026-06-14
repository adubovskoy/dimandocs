// Holds the highlight target for the next in-app navigation. The chunk snippet
// cannot live in the URL hash, so it is passed here instead and consumed once
// by the destination Document view.
let pending = null

// setNavTarget stores { anchor, snippet } to apply after the next navigation.
export function setNavTarget(target) {
  pending = target
}

// takeNavTarget returns and clears the pending target (null if none).
export function takeNavTarget() {
  const t = pending
  pending = null
  return t
}
