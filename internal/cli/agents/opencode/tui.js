// Installed by Kova (`kova skill setup`), which replaces it as Kova
// updates; `kova skill remove` removes it. Inside Kova, it tells Kova the
// session this terminal shows, to resume it after Kova's background
// service restarts, and to tell its agent where it runs (index.js).
import { execFile } from "node:child_process"

const KOVA = __KOVA__

function report(sessionID) {
  const child = execFile(KOVA, ["hook", "opencode"], { timeout: 5000 }, () => {})
  child.on("error", () => {})
  child.stdin?.end(JSON.stringify({ hook_event_name: "SessionStart", session_id: sessionID }))
}

export default {
  id: "kova",
  setup(context) {
    if (!process.env.KOVA_PANE) return
    // The session shown, or the one a subagent's session belongs to.
    const root = (id) => {
      const seen = new Set()
      while (typeof id === "string" && !seen.has(id)) {
        seen.add(id)
        const session = context.data.session.get(id)
        if (!session) return
        if (!session.parentID) return id
        id = session.parentID
      }
    }
    let reported
    const poll = setInterval(() => {
      const route = context.ui.router.current()
      const id = route?.type === "session" ? root(route.sessionID) : undefined
      if (id && id !== reported) {
        reported = id
        report(id)
      }
    }, 250)
    return () => clearInterval(poll)
  },
}
