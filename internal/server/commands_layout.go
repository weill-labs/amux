package server

import (
	"fmt"
	"strconv"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/remoteref"
	"github.com/weill-labs/amux/internal/render"
	commandpkg "github.com/weill-labs/amux/internal/server/commands"
	layoutcmd "github.com/weill-labs/amux/internal/server/commands/layout"
	mirrorpkg "github.com/weill-labs/amux/internal/server/mirror"
)

const (
	copyModeUsage = "usage: copy-mode [pane] [--wait ui=copy-mode-shown] [--timeout <duration>]"
)

type killCommandArgs struct {
	paneRef string
	cleanup bool
	remote  bool
	timeout time.Duration
}

// ValidateKillCommandArgs validates kill CLI arguments without mutating state.
func ValidateKillCommandArgs(args []string) error {
	return layoutcmd.ValidateKillCommandArgs(args)
}

// FormatKillCommandError rewrites usage errors for the requested command name.
func FormatKillCommandError(err error, command string) string {
	return layoutcmd.FormatKillCommandError(err, command)
}

func dirName(d mux.SplitDir) string {
	return layoutcmd.DirName(d)
}

func activePaneRender(w *mux.Window) []paneRender {
	if w == nil || w.ActivePane == nil {
		return nil
	}
	return []paneRender{{
		paneID: w.ActivePane.ID,
		data:   []byte(w.ActivePane.RenderScreen()),
	}}
}

type createPanePlacement uint8

const (
	createPanePlacementSplitAt createPanePlacement = iota
	createPanePlacementRootSplit
	createPanePlacementColumnFill
)

type createPaneRequest struct {
	paneRef   string
	windowRef string
	name      string
	task      string
	color     string
	dir       mux.SplitDir
	attach    *remoteref.Ref
}

type createPaneSnapshot struct {
	inheritPane              *mux.Pane
	windowWidth              int
	windowHeight             int
	inheritHost              string
	inheritProxy             bool
	targetPaneID             uint32
	autoRootSplit            bool
	treatLeadPaneAsWindowRef bool
	mirrorTarget             *mirroredCreatePaneTarget
}

type mirroredCreatePaneTarget struct {
	windowRef      mirrorpkg.WindowRef
	targetPaneName string
}

const (
	inheritedPaneCwdResolveAttempts = 3
	inheritedPaneCwdRetryDelay      = 25 * time.Millisecond
)

func resolveInheritedPaneDir(sess *Session, pane *mux.Pane) string {
	if pane == nil {
		return ""
	}
	for attempt := 0; attempt < inheritedPaneCwdResolveAttempts; attempt++ {
		cwd, _ := sess.detectPaneCwdBranch(pane)
		if cwd != "" {
			return cwd
		}
		if attempt+1 < inheritedPaneCwdResolveAttempts {
			time.Sleep(inheritedPaneCwdRetryDelay)
		}
	}
	if cwd := pane.LiveCwd(); cwd != "" {
		return cwd
	}
	return pane.Meta.Dir
}

type respawnTarget struct {
	pane         *mux.Pane
	colorProfile string
	startDir     string
	metaDir      string
}

func runCreatePane(ctx *CommandContext, actorPaneID uint32, command string, placement createPanePlacement, req createPaneRequest, keepFocus bool) commandpkg.Result {
	snapshot, err := queryCreatePaneSnapshot(ctx.Sess, actorPaneID, command, placement, req.paneRef, req.windowRef)
	if err != nil {
		return commandpkg.Result{Err: err}
	}
	if req.attach != nil {
		return runCreateMirrorPane(ctx, actorPaneID, command, placement, req, keepFocus, snapshot)
	}
	if snapshot.mirrorTarget != nil {
		return runCreatePaneInRemoteMirror(ctx, command, placement, req, keepFocus, snapshot)
	}

	meta := mux.PaneMeta{
		Name:  req.name,
		Task:  req.task,
		Color: req.color,
		Dir:   resolveInheritedPaneDir(ctx.Sess, snapshot.inheritPane),
	}
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w, err := resolveCreatePaneWindow(mctx, actorPaneID, placement, snapshot)
		if err != nil {
			return commandMutationResult{err: err}
		}
		prepared, err := mctx.preparePendingLocalPane(ctx.Srv, meta, w.Width, mux.PaneContentHeight(w.Height), "")
		if err != nil {
			return commandMutationResult{err: err}
		}
		pane := prepared.pane
		if err := placeCreatedPaneInWindow(w, placement, snapshot, pane, req.dir, keepFocus); err != nil {
			return cleanupFailedPaneMutationContext(mctx, pane, err)
		}
		mctx.startPendingLocalPaneBuild(ctx.Srv, pane, prepared.build)
		return commandMutationResult{
			output:          createPaneOutput(command, req.dir, pane),
			broadcastLayout: true,
		}
	}))
}

func runCreatePaneInRemoteMirror(ctx *CommandContext, command string, placement createPanePlacement, req createPaneRequest, keepFocus bool, snapshot createPaneSnapshot) commandpkg.Result {
	target := snapshot.mirrorTarget
	if target == nil {
		return commandpkg.Result{Err: fmt.Errorf("remote mirror target is missing")}
	}
	host, err := lookupRemoteHost(target.windowRef.Host)
	if err != nil {
		return commandpkg.Result{Err: err}
	}
	args := remoteCreatePaneArgs(command, placement, req, keepFocus, *target)
	msg, err := runRemoteOneShotCommand(ctx.context(), host, command, args)
	if err != nil {
		return commandpkg.Result{Err: err}
	}
	if msg == nil || msg.CmdOutput == "" {
		return commandpkg.Result{Err: fmt.Errorf("%s forwarded to remote mirror produced no result", command)}
	}
	return commandpkg.Result{Output: msg.CmdOutput}
}

func remoteCreatePaneArgs(command string, placement createPanePlacement, req createPaneRequest, keepFocus bool, target mirroredCreatePaneTarget) []string {
	args := make([]string, 0, 12)
	if command == "split" {
		if target.targetPaneName != "" {
			args = append(args, target.targetPaneName)
		}
		if placement == createPanePlacementRootSplit {
			args = append(args, "root")
		}
		args = appendCreatePaneDirArg(args, req.dir)
		args = appendCreatePaneFocusArg(args, keepFocus)
		return appendCreatePaneMetaArgs(args, req)
	}

	if placement == createPanePlacementColumnFill {
		args = append(args, "--auto")
	} else if placement == createPanePlacementRootSplit {
		args = append(args, "--root")
	}
	if req.windowRef != "" {
		args = append(args, "--window", target.windowRef.WindowName)
	} else if target.targetPaneName != "" {
		args = append(args, "--at", target.targetPaneName)
	}
	if placement != createPanePlacementColumnFill {
		args = appendCreatePaneDirArg(args, req.dir)
	}
	args = appendCreatePaneFocusArg(args, keepFocus)
	return appendCreatePaneMetaArgs(args, req)
}

func appendCreatePaneDirArg(args []string, dir mux.SplitDir) []string {
	if dir == mux.SplitVertical {
		return append(args, "--vertical")
	}
	return append(args, "--horizontal")
}

func appendCreatePaneFocusArg(args []string, keepFocus bool) []string {
	if keepFocus {
		return args
	}
	return append(args, "--focus")
}

func appendCreatePaneMetaArgs(args []string, req createPaneRequest) []string {
	if req.name != "" {
		args = append(args, "--name", req.name)
	}
	if req.task != "" {
		args = append(args, "--task", req.task)
	}
	if req.color != "" {
		args = append(args, "--color", req.color)
	}
	return args
}

func runCreateMirrorPane(ctx *CommandContext, actorPaneID uint32, command string, placement createPanePlacement, req createPaneRequest, keepFocus bool, snapshot createPaneSnapshot) commandpkg.Result {
	// Resolve the canonical selector up-front, mirroring `remote attach`.
	// Without this, an unknown host or missing pane would create a mirror pane
	// that can never connect while the command reports success.
	ref, err := resolveRemotePaneRef(ctx.context(), *req.attach)
	if err != nil {
		return commandpkg.Result{Err: err}
	}
	meta := mux.PaneMeta{
		Name:  req.name,
		Host:  ref.Host,
		Task:  req.task,
		Color: req.color,
		Dir:   resolveInheritedPaneDir(ctx.Sess, snapshot.inheritPane),
	}
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w, err := resolveCreatePaneWindow(mctx, actorPaneID, placement, snapshot)
		if err != nil {
			return commandMutationResult{err: err}
		}
		pane, err := mctx.prepareMirrorPane(meta, ref, w.Width, mux.PaneContentHeight(w.Height))
		if err != nil {
			return commandMutationResult{err: err}
		}
		if err := placeCreatedPaneInWindow(w, placement, snapshot, pane, req.dir, keepFocus); err != nil {
			return cleanupFailedPaneMutationContext(mctx, pane, err)
		}
		if err := mctx.trackMirrorPane(pane, ref); err != nil {
			return cleanupFailedPaneMutationContext(mctx, pane, err)
		}
		return commandMutationResult{
			output:          createPaneOutput(command, req.dir, pane),
			broadcastLayout: true,
		}
	}))
}

func queryCreatePaneSnapshot(sess *Session, actorPaneID uint32, command string, placement createPanePlacement, paneRef, windowRef string) (createPaneSnapshot, error) {
	return enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (createPaneSnapshot, error) {
		if placement == createPanePlacementColumnFill {
			resolvedWindowRef, err := resolveCreatePaneWindowHint(sess, actorPaneID, paneRef, windowRef)
			if err != nil {
				return createPaneSnapshot{}, err
			}
			return queryColumnFillCreatePaneSnapshot(sess, actorPaneID, command, resolvedWindowRef)
		}
		if paneRef != "" {
			pane, resolvedWindow, err := sess.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
			if err != nil {
				return createPaneSnapshot{}, err
			}
			if resolvedWindow == nil {
				return createPaneSnapshot{}, fmt.Errorf("pane not in any window")
			}
			return createPaneSnapshotWithMirrorTarget(sess, resolvedWindow, pane, createPaneSnapshot{
				inheritPane:              pane,
				windowWidth:              resolvedWindow.Width,
				windowHeight:             resolvedWindow.Height,
				inheritHost:              pane.Meta.Host,
				inheritProxy:             pane.IsProxy(),
				targetPaneID:             pane.ID,
				treatLeadPaneAsWindowRef: command == "spawn",
			})
		}
		w, err := resolveCreatePaneTargetWindow(sess, actorPaneID, command, windowRef)
		if err != nil {
			return createPaneSnapshot{}, err
		}
		if w == nil {
			return createPaneSnapshot{}, createPaneWindowError(command)
		}
		if w.ActivePane == nil {
			return createPaneSnapshot{}, fmt.Errorf("no active pane")
		}
		mirrorTargetPane := w.ActivePane
		if windowRef != "" {
			// Explicit --window forwarding only needs the remote window name.
			mirrorTargetPane = nil
		}
		return createPaneSnapshotWithMirrorTarget(sess, w, mirrorTargetPane, createPaneSnapshot{
			inheritPane:              w.ActivePane,
			windowWidth:              w.Width,
			windowHeight:             w.Height,
			inheritHost:              w.ActivePane.Meta.Host,
			inheritProxy:             w.ActivePane.IsProxy(),
			targetPaneID:             w.ActivePane.ID,
			treatLeadPaneAsWindowRef: command == "spawn",
		})
	})
}

func createPaneSnapshotWithMirrorTarget(sess *Session, w *mux.Window, pane *mux.Pane, snapshot createPaneSnapshot) (createPaneSnapshot, error) {
	target, ok, err := remoteMirrorCreatePaneTarget(sess, w, pane)
	if err != nil {
		return createPaneSnapshot{}, err
	}
	if ok {
		snapshot.mirrorTarget = &target
	}
	return snapshot, nil
}

func remoteMirrorCreatePaneTarget(sess *Session, w *mux.Window, pane *mux.Pane) (mirroredCreatePaneTarget, bool, error) {
	if sess == nil || w == nil || sess.windowMirrorSigs == nil {
		return mirroredCreatePaneTarget{}, false, nil
	}
	if _, ok := sess.windowMirrorSigs[w.ID]; !ok {
		return mirroredCreatePaneTarget{}, false, nil
	}
	if sess.mirror == nil {
		return mirroredCreatePaneTarget{}, false, fmt.Errorf("window %q is a remote mirror but mirror manager is not configured", w.Name)
	}
	info, ok := sess.mirror.WindowMirrorInfos()[w.ID]
	if !ok {
		return mirroredCreatePaneTarget{}, false, fmt.Errorf("window %q is not tracked by the remote mirror manager", w.Name)
	}
	target := mirroredCreatePaneTarget{windowRef: info.Ref}
	if pane != nil {
		ref, ok := sess.mirror.RemoteRef(pane.ID)
		if !ok || ref == nil || ref.PaneName == "" {
			return mirroredCreatePaneTarget{}, false, fmt.Errorf("pane %s is not tracked by the remote mirror manager", pane.Meta.Name)
		}
		target.targetPaneName = ref.PaneName
	}
	return target, true, nil
}

func resolveCreatePaneWindowHint(sess *Session, actorPaneID uint32, paneRef, windowRef string) (string, error) {
	if paneRef == "" {
		return windowRef, nil
	}
	_, resolvedWindow, err := sess.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
	if err != nil {
		return "", err
	}
	if resolvedWindow == nil {
		return "", fmt.Errorf("pane not in any window")
	}
	return strconv.Itoa(int(resolvedWindow.ID)), nil
}

func resolveCreatePaneTargetWindow(sess *Session, actorPaneID uint32, command, windowRef string) (*mux.Window, error) {
	if windowRef != "" {
		if windowID, err := strconv.Atoi(windowRef); err == nil {
			if w := sess.windowByID(uint32(windowID)); w != nil {
				return w, nil
			}
		}
		w := sess.resolveWindow(windowRef)
		if w == nil {
			return nil, fmt.Errorf("window %q not found", windowRef)
		}
		return w, nil
	}
	w := sess.windowForActor(actorPaneID)
	if w == nil {
		return nil, createPaneWindowError(command)
	}
	return w, nil
}

func queryColumnFillCreatePaneSnapshot(sess *Session, actorPaneID uint32, command, windowRef string) (createPaneSnapshot, error) {
	w, err := resolveCreatePaneTargetWindow(sess, actorPaneID, command, windowRef)
	if err != nil {
		return createPaneSnapshot{}, err
	}

	plan, err := w.PlanColumnFillSpawn()
	if err != nil {
		return createPaneSnapshot{}, err
	}
	inheritPane := sess.findPaneByID(plan.InheritPaneID)
	if inheritPane == nil {
		return createPaneSnapshot{}, fmt.Errorf("pane %d not found", plan.InheritPaneID)
	}
	targetPaneID := plan.SplitTargetPaneID
	if plan.RootSplit {
		targetPaneID = plan.InheritPaneID
	}
	return createPaneSnapshotWithMirrorTarget(sess, w, inheritPane, createPaneSnapshot{
		inheritPane:   inheritPane,
		windowWidth:   w.Width,
		windowHeight:  w.Height,
		inheritHost:   inheritPane.Meta.Host,
		inheritProxy:  inheritPane.IsProxy(),
		targetPaneID:  targetPaneID,
		autoRootSplit: plan.RootSplit,
	})
}

func resolveCreatePaneWindow(ctx *MutationContext, actorPaneID uint32, placement createPanePlacement, snapshot createPaneSnapshot) (*mux.Window, error) {
	w := ctx.findWindowByPaneID(snapshot.targetPaneID)
	if w == nil {
		return nil, fmt.Errorf("pane not in any window")
	}
	return w, nil
}

func placeCreatedPaneInWindow(w *mux.Window, placement createPanePlacement, snapshot createPaneSnapshot, pane *mux.Pane, dir mux.SplitDir, keepFocus bool) error {
	opts := mux.SplitOptions{
		KeepFocus:                keepFocus || w.ZoomedPaneID != 0,
		TreatLeadPaneAsWindowRef: snapshot.treatLeadPaneAsWindowRef,
	}
	switch placement {
	case createPanePlacementSplitAt:
		_, err := w.SplitPaneWithOptions(snapshot.targetPaneID, dir, pane, opts)
		return err
	case createPanePlacementRootSplit:
		_, err := w.SplitRootWithOptions(dir, pane, opts)
		return err
	case createPanePlacementColumnFill:
		if snapshot.autoRootSplit {
			if _, err := w.SplitRootWithOptions(mux.SplitVertical, pane, opts); err != nil {
				return err
			}
		} else {
			if _, err := w.SplitPaneWithOptions(snapshot.targetPaneID, mux.SplitHorizontal, pane, opts); err != nil {
				return err
			}
		}
		w.EqualizeWithOptions(true, true, opts)
		return nil
	default:
		return fmt.Errorf("unknown create-pane placement: %d", placement)
	}
}

func createPaneWindowError(command string) error {
	if command == "split" {
		return fmt.Errorf("no active pane")
	}
	return fmt.Errorf("no window")
}

func createPaneOutput(command string, dir mux.SplitDir, pane *mux.Pane) string {
	switch command {
	case "split":
		return fmt.Sprintf("Split %s: new pane %s\n", dirName(dir), pane.Meta.Name)
	default:
		return fmt.Sprintf("Spawned %s in pane %d\n", pane.Meta.Name, pane.ID)
	}
}

type layoutCommandContext struct {
	*CommandContext
}

func (ctx layoutCommandContext) Split(actorPaneID uint32, args layoutcmd.SplitArgs) commandpkg.Result {
	return runSplit(ctx.CommandContext, actorPaneID, args)
}

func (ctx layoutCommandContext) Focus(actorPaneID uint32, direction string) commandpkg.Result {
	return runFocus(ctx.CommandContext, actorPaneID, direction)
}

func (ctx layoutCommandContext) Rename(actorPaneID uint32, paneRef, name string) commandpkg.Result {
	return runRename(ctx.CommandContext, actorPaneID, paneRef, name)
}

func (ctx layoutCommandContext) Spawn(actorPaneID uint32, args layoutcmd.SpawnArgs) commandpkg.Result {
	return runSpawn(ctx.CommandContext, actorPaneID, args)
}

func (ctx layoutCommandContext) Zoom(actorPaneID uint32, paneRef string) commandpkg.Result {
	return runZoom(ctx.CommandContext, actorPaneID, paneRef)
}

func (ctx layoutCommandContext) Reset(actorPaneID uint32, paneRef string) commandpkg.Result {
	return runReset(ctx.CommandContext, actorPaneID, paneRef)
}

func (ctx layoutCommandContext) Kill(actorPaneID uint32, args layoutcmd.KillArgs) commandpkg.Result {
	return runKill(ctx.CommandContext, actorPaneID, killCommandArgs{
		paneRef: args.PaneRef,
		cleanup: args.Cleanup,
		remote:  args.Remote,
		timeout: args.Timeout,
	})
}

func (ctx layoutCommandContext) Undo() commandpkg.Result {
	return runUndo(ctx.CommandContext)
}

func (ctx layoutCommandContext) CopyMode(actorPaneID uint32, opts layoutcmd.CopyModeOptions) commandpkg.Result {
	return runCopyMode(ctx.CommandContext, actorPaneID, copyModeOptions{
		paneRef:           opts.PaneRef,
		waitCopyModeShown: opts.WaitCopyModeShown,
		waitTimeout:       opts.WaitTimeout,
	})
}

func (ctx layoutCommandContext) NewWindow(name string) commandpkg.Result {
	return runNewWindow(ctx.CommandContext, name)
}

func (ctx layoutCommandContext) CloseWindow() commandpkg.Result {
	return runCloseWindow(ctx.CommandContext)
}

func (ctx layoutCommandContext) SelectWindow(ref string) commandpkg.Result {
	return runSelectWindow(ctx.CommandContext, ref)
}

func (ctx layoutCommandContext) NextWindow() commandpkg.Result {
	return runNextWindow(ctx.CommandContext)
}

func (ctx layoutCommandContext) PrevWindow() commandpkg.Result {
	return runPrevWindow(ctx.CommandContext)
}

func (ctx layoutCommandContext) RenameWindow(name string) commandpkg.Result {
	return runRenameWindow(ctx.CommandContext, name)
}

func (ctx layoutCommandContext) ReorderWindow(from, to int) commandpkg.Result {
	return runReorderWindow(ctx.CommandContext, from, to)
}

func (ctx layoutCommandContext) ResizeBorder(x, y, delta int) commandpkg.Result {
	return runResizeBorder(ctx.CommandContext, x, y, delta)
}

func (ctx layoutCommandContext) ResizeActive(direction string, delta int) commandpkg.Result {
	return runResizeActive(ctx.CommandContext, direction, delta)
}

func (ctx layoutCommandContext) ResizePane(actorPaneID uint32, paneRef, direction string, delta int) commandpkg.Result {
	return runResizePane(ctx.CommandContext, actorPaneID, paneRef, direction, delta)
}

func (ctx layoutCommandContext) Equalize(widths, heights bool) commandpkg.Result {
	return runEqualize(ctx.CommandContext, widths, heights)
}

func (ctx layoutCommandContext) ResizeWindow(cols, rows int) commandpkg.Result {
	return runResizeWindow(ctx.CommandContext, cols, rows)
}

func (ctx layoutCommandContext) SetLead(actorPaneID uint32, paneRef string) commandpkg.Result {
	return runSetLead(ctx.CommandContext, actorPaneID, paneRef)
}

func (ctx layoutCommandContext) UnsetLead(actorPaneID uint32) commandpkg.Result {
	return runUnsetLead(ctx.CommandContext, actorPaneID)
}

func (ctx layoutCommandContext) ToggleLead(actorPaneID uint32) commandpkg.Result {
	return runToggleLead(ctx.CommandContext, actorPaneID)
}

func createPaneRequestFromSplitArgs(args layoutcmd.SplitArgs) createPaneRequest {
	return createPaneRequest{
		paneRef: args.PaneRef,
		name:    args.Name,
		task:    args.Task,
		color:   args.Color,
		dir:     args.Dir,
	}
}

func createPaneRequestFromSpawnArgs(args layoutcmd.SpawnArgs) createPaneRequest {
	var attach *remoteref.Ref
	if args.Attach != nil {
		ref := args.Attach.Ref
		attach = &ref
	}
	return createPaneRequest{
		paneRef:   args.PaneRef,
		windowRef: args.WindowRef,
		name:      args.Meta.Name,
		task:      args.Meta.Task,
		color:     args.Meta.Color,
		dir:       args.Dir,
		attach:    attach,
	}
}

func runSplit(ctx *CommandContext, actorPaneID uint32, args layoutcmd.SplitArgs) commandpkg.Result {
	placement := createPanePlacementSplitAt
	if args.RootLevel {
		placement = createPanePlacementRootSplit
	}
	return runCreatePane(ctx, actorPaneID, "split", placement, createPaneRequestFromSplitArgs(args), !args.Focus)
}

func cmdSplit(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Split(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runFocus(ctx *CommandContext, actorPaneID uint32, direction string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.activeWindow()
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no session")}
		}
		switch direction {
		case "next", "left", "right", "up", "down":
			w.Focus(direction)
			pane := w.ActivePane
			return commandMutationResult{
				output:          fmt.Sprintf("Focused %s\n", pane.Meta.Name),
				broadcastLayout: true,
				paneRenders:     activePaneRender(w),
			}
		default:
			pane, pw, err := mctx.resolvePaneAcrossWindowsForActor(actorPaneID, direction)
			if err != nil {
				return commandMutationResult{err: err}
			}
			if pw != nil {
				mctx.activateWindow(pw)
				pw.FocusPane(pane)
			}
			return commandMutationResult{
				output:          fmt.Sprintf("Focused %s\n", pane.Meta.Name),
				broadcastLayout: true,
				paneRenders:     activePaneRender(pw),
			}
		}
	}))
}

func cmdFocus(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Focus(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runRename(ctx *CommandContext, actorPaneID uint32, paneRef, name string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		pane, _, err := mctx.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
		if err != nil {
			return commandMutationResult{err: err}
		}
		oldName := pane.Meta.Name
		if oldName == name {
			return commandMutationResult{output: "Pane name unchanged\n"}
		}
		for _, candidate := range mctx.Panes {
			if candidate.ID != pane.ID && candidate.Meta.Name == name {
				return commandMutationResult{err: fmt.Errorf("pane %q already exists", name)}
			}
		}

		pane.Meta.Name = name
		mctx.prunePaneEventSubs(oldName)
		return commandMutationResult{
			output:          fmt.Sprintf("Renamed %s to %s\n", oldName, name),
			broadcastLayout: true,
		}
	}))
}

func cmdRename(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Rename(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runSpawn(ctx *CommandContext, actorPaneID uint32, args layoutcmd.SpawnArgs) commandpkg.Result {
	placement := createPanePlacementSplitAt
	if args.Auto {
		placement = createPanePlacementColumnFill
	} else if args.RootLevel {
		placement = createPanePlacementRootSplit
	}
	return runCreatePane(ctx, actorPaneID, "spawn", placement, createPaneRequestFromSpawnArgs(args), !args.Focus)
}

func cmdSpawn(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Spawn(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runZoom(ctx *CommandContext, actorPaneID uint32, paneRef string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.activeWindow()
		if paneRef != "" {
			// When zooming a named pane, resolve from the actor's window.
			// Zoom without args always toggles in the active window.
			w = mctx.windowForActor(actorPaneID)
		}
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no session")}
		}
		var pane *mux.Pane
		if paneRef != "" {
			var err error
			pane, err = w.ResolvePane(paneRef)
			if err != nil {
				return commandMutationResult{err: err}
			}
		} else {
			pane = w.ActivePane
		}
		if pane == nil {
			return commandMutationResult{err: fmt.Errorf("no active pane")}
		}
		willUnzoom := w.ZoomedPaneID == pane.ID
		if err := w.Zoom(pane.ID); err != nil {
			return commandMutationResult{err: err}
		}
		verb := "Zoomed"
		if willUnzoom {
			verb = "Unzoomed"
		}
		return commandMutationResult{
			output:          fmt.Sprintf("%s %s\n", verb, pane.Meta.Name),
			broadcastLayout: true,
		}
	}))
}

func cmdZoom(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Zoom(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runReset(ctx *CommandContext, actorPaneID uint32, paneRef string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		pane, w, err := mctx.resolvePaneAcrossWindowsForActor(actorPaneID, paneRef)
		if err != nil {
			return commandMutationResult{err: err}
		}

		pane.ResetState()
		return clearedPaneRenderResult(fmt.Sprintf("Reset %s\n", pane.Meta.Name), pane, w != nil, nil, nil)
	}))
}

func cmdRespawn(ctx *CommandContext) {
	target, err := queryRespawnTarget(ctx.Sess, ctx.ActorPaneID, ctx.Args)
	if err != nil {
		ctx.replyErr(err.Error())
		return
	}
	if target.pane.IsProxy() {
		ctx.replyErr("cannot respawn proxy pane")
		return
	}

	startDir := target.startDir
	if startDir == "" {
		cwd, _ := target.pane.DetectCwdBranch()
		if cwd != "" {
			startDir = cwd
		}
	}
	if startDir == "" {
		startDir = target.metaDir
	}
	newPane, err := ctx.Sess.buildConfiguredLocalPane(ctx.Srv, localPaneBuildRequest{
		sourcePane:   target.pane,
		sessionName:  ctx.Sess.Name,
		colorProfile: target.colorProfile,
		startDir:     startDir,
		onOutput:     ctx.Sess.paneOutputCallback(),
		onExit:       ctx.Sess.paneExitCallback(),
	})
	if err != nil {
		ctx.replyErr(err.Error())
		return
	}

	ctx.replyCommandMutation(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		pane := mctx.findPaneByID(target.pane.ID)
		if pane == nil {
			newPane.SuppressCallbacks()
			mctx.ScheduleClose(newPane)
			return commandMutationResult{err: fmt.Errorf("pane %q not found", target.pane.Meta.Name)}
		}
		if pane != target.pane {
			newPane.SuppressCallbacks()
			mctx.ScheduleClose(newPane)
			return commandMutationResult{err: fmt.Errorf("pane %q changed during respawn", target.pane.Meta.Name)}
		}
		w := mctx.findWindowByPaneID(pane.ID)
		if w == nil {
			newPane.SuppressCallbacks()
			mctx.ScheduleClose(newPane)
			return commandMutationResult{err: fmt.Errorf("pane not in any window")}
		}
		if err := mctx.replacePaneInstance(pane, newPane, w); err != nil {
			newPane.SuppressCallbacks()
			mctx.ScheduleClose(newPane)
			return commandMutationResult{err: err}
		}

		pane.SuppressCallbacks()
		mctx.ScheduleStart(newPane)
		mctx.ScheduleClose(pane)
		return clearedPaneRenderResult(
			fmt.Sprintf("Respawned %s\n", newPane.Meta.Name),
			newPane,
			true,
			nil,
			nil,
		)
	}))
}

func queryRespawnTarget(sess *Session, actorPaneID uint32, args []string) (respawnTarget, error) {
	return enqueueSessionQueryOnState(sess.context(), sess, func(sess *Session) (respawnTarget, error) {
		pane, _, err := sess.resolvePaneWindowForActor(actorPaneID, "respawn", args)
		if err != nil {
			return respawnTarget{}, err
		}
		return respawnTarget{
			pane:         pane,
			colorProfile: sess.paneLaunchColorProfile(nil),
			startDir:     pane.LiveCwd(),
			metaDir:      pane.Meta.Dir,
		}, nil
	})
}

func clearedPaneRenderResult(output string, pane *mux.Pane, includeRender bool, startPanes, closePanes []*mux.Pane) commandMutationResult {
	res := commandMutationResult{
		output: output,
		paneHistories: []paneHistoryUpdate{{
			paneID:  pane.ID,
			history: nil,
		}},
		startPanes: startPanes,
		closePanes: closePanes,
	}
	if includeRender {
		res.paneRenders = []paneRender{{
			paneID: pane.ID,
			data:   append([]byte("\x1bc"), []byte(pane.RenderScreen())...),
		}}
	}
	return res
}

func cmdReset(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Reset(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runKill(ctx *CommandContext, actorPaneID uint32, opts killCommandArgs) commandpkg.Result {
	if opts.remote {
		return runRemoteKill(ctx, opts)
	}
	target, err := ctx.Sess.queryKillTargetContext(ctx.context(), actorPaneID, opts.paneRef)
	if err != nil {
		return commandpkg.Result{Err: err}
	}
	if target.paneID == 0 {
		return commandpkg.Result{}
	}

	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		pane := mctx.findPaneByID(target.paneID)
		if pane == nil {
			return commandMutationResult{err: fmt.Errorf("pane %q not found", target.paneName)}
		}
		if opts.cleanup {
			if err := mctx.beginPaneCleanupKill(pane, opts.timeout); err != nil {
				return commandMutationResult{err: err}
			}
			return commandMutationResult{
				output: fmt.Sprintf("Cleaning up %s\n", pane.Meta.Name),
			}
		}

		removed := mctx.softClosePane(pane.ID)
		if removed.pane == nil {
			return commandMutationResult{}
		}

		mctx.appendPaneLog(paneLogEventExit, removed.pane, "killed")
		mctx.emitEvent(Event{
			Type:     EventPaneExit,
			PaneID:   pane.ID,
			PaneName: removed.paneName,
			Host:     removed.pane.Meta.Host,
			Reason:   "killed",
		})

		if removed.sendExit {
			mctx.ScheduleClose(removed.pane)
			return commandMutationResult{
				output:         fmt.Sprintf("Killed %s (session exiting)\n", removed.paneName),
				sendExit:       true,
				shutdownServer: true,
			}
		}

		res := commandMutationResult{
			broadcastLayout: removed.broadcastLayout,
		}
		if removed.closedWindow != "" {
			res.output = fmt.Sprintf("Killed %s (closed %s)\n", removed.paneName, removed.closedWindow)
		} else {
			res.output = fmt.Sprintf("Killed %s\n", removed.paneName)
		}
		return res
	}))
}

func cmdKill(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Kill(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runUndo(ctx *CommandContext) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		pane, err := mctx.undoClosePane()
		if err != nil {
			return commandMutationResult{err: err}
		}
		return commandMutationResult{
			output:          fmt.Sprintf("Restored %s\n", pane.Meta.Name),
			broadcastLayout: true,
		}
	}))
}

func cmdUndo(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Undo(layoutCommandContext{ctx}, ctx.Args))
}

type copyModeOptions struct {
	paneRef           string
	waitCopyModeShown bool
	waitTimeout       time.Duration
}

func parseCopyModeArgs(args []string) (copyModeOptions, error) {
	parsed, err := layoutcmd.ParseCopyModeArgs(args, defaultCommandUIWaitTimeout)
	if err != nil {
		return copyModeOptions{}, err
	}
	return copyModeOptions{
		paneRef:           parsed.PaneRef,
		waitCopyModeShown: parsed.WaitCopyModeShown,
		waitTimeout:       parsed.WaitTimeout,
	}, nil
}

func runCopyMode(ctx *CommandContext, actorPaneID uint32, opts copyModeOptions) commandpkg.Result {
	var err error
	var pane resolvedPaneRef
	if opts.paneRef == "" {
		pane, err = enqueueSessionQueryOnState(ctx.context(), ctx.Sess, func(sess *Session) (resolvedPaneRef, error) {
			w := sess.activeWindow()
			if w == nil || w.ActivePane == nil {
				return resolvedPaneRef{}, fmt.Errorf("no active pane")
			}
			return resolvedPaneRef{
				pane:     w.ActivePane,
				window:   w,
				paneID:   w.ActivePane.ID,
				paneName: w.ActivePane.Meta.Name,
				windowID: w.ID,
			}, nil
		})
	} else {
		pane, err = ctx.Sess.queryResolvedPaneForActorContext(ctx.context(), actorPaneID, opts.paneRef)
	}
	if err != nil {
		return commandpkg.Result{Err: err}
	}

	var uiWait uiClientSnapshot
	if opts.waitCopyModeShown {
		uiWait, err = ctx.Sess.queryUIClientContext(ctx.context(), "", proto.UIEventCopyModeShown)
		if err != nil {
			return commandpkg.Result{Err: err}
		}
	}

	ctx.Sess.broadcast(&Message{Type: MsgTypeCopyMode, PaneID: pane.paneID})
	if opts.waitCopyModeShown {
		if err := waitForNextUIEventContext(ctx.context(), ctx.Sess, uiWait, proto.UIEventCopyModeShown, opts.waitTimeout); err != nil {
			return commandpkg.Result{Err: err}
		}
	}
	return commandpkg.Result{Output: fmt.Sprintf("Copy mode entered for %s\n", pane.paneName)}
}

func cmdCopyMode(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.CopyMode(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runNewWindow(ctx *CommandContext, name string) commandpkg.Result {
	snap, err := ctx.Sess.queryActiveWindowSnapshotContext(ctx.context())
	if err != nil {
		return commandpkg.Result{Err: err}
	}
	meta := mux.PaneMeta{Dir: resolveInheritedPaneDir(ctx.Sess, snap.activePane)}
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.activeWindow()
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no session")}
		}
		prepared, err := mctx.preparePendingLocalPane(ctx.Srv, meta, w.Width, mux.PaneContentHeight(w.Height), "")
		if err != nil {
			return commandMutationResult{err: err}
		}
		pane := prepared.pane

		winID := mctx.nextWindowID()
		newWin := mux.NewWindow(pane, w.Width, w.Height)
		newWin.ID = winID
		newWin.LeadPaneID = pane.ID
		if name != "" {
			newWin.Name = name
		} else {
			newWin.Name = fmt.Sprintf(WindowNameFormat, winID)
		}
		mctx.Windows = append(mctx.Windows, newWin)
		mctx.activateWindow(newWin)
		mctx.startPendingLocalPaneBuild(ctx.Srv, pane, prepared.build)

		return commandMutationResult{
			output:          fmt.Sprintf("Created %s\n", newWin.Name),
			broadcastLayout: true,
		}
	}))
}

func runCloseWindow(ctx *CommandContext) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.activeWindow()
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no window")}
		}
		name := w.Name
		paneIDs := windowPaneIDs(w)
		if len(paneIDs) == 0 {
			return commandMutationResult{err: fmt.Errorf("window %q has no panes", name)}
		}

		detachWindowMirror(mctx, w)

		removedPanes := make([]*mux.Pane, 0, len(paneIDs))
		removedCount := 0
		for _, paneID := range paneIDs {
			removed := mctx.softClosePane(paneID)
			if removed.pane == nil {
				continue
			}
			removedCount++
			removedPanes = append(removedPanes, removed.pane)
			mctx.appendPaneLog(paneLogEventExit, removed.pane, "closed window")
			mctx.emitEvent(Event{
				Type:     EventPaneExit,
				PaneID:   removed.pane.ID,
				PaneName: removed.paneName,
				Host:     removed.pane.Meta.Host,
				Reason:   "closed window",
			})
			if removed.sendExit {
				for _, pane := range removedPanes {
					mctx.ScheduleClose(pane)
				}
				return commandMutationResult{
					output:         fmt.Sprintf("Closed window %s (session exiting)\n", name),
					sendExit:       true,
					shutdownServer: true,
				}
			}
		}
		if removedCount == 0 {
			return commandMutationResult{err: fmt.Errorf("window %q has no panes to close", name)}
		}
		return commandMutationResult{
			output:          fmt.Sprintf("Closed window %s (%s)\n", name, paneCountLabel(removedCount)),
			broadcastLayout: true,
			paneRenders:     activePaneRender(mctx.activeWindow()),
		}
	}))
}

func detachWindowMirror(mctx *MutationContext, w *mux.Window) {
	if mctx == nil || mctx.sess == nil || w == nil {
		return
	}
	if _, ok := mctx.sess.windowMirrorSigs[w.ID]; !ok {
		return
	}
	if mctx.sess.mirror != nil {
		mctx.sess.mirror.DetachWindow(w.ID)
	}
	delete(mctx.sess.windowMirrorSigs, w.ID)
}

func paneCountLabel(n int) string {
	if n == 1 {
		return "1 pane"
	}
	return fmt.Sprintf("%d panes", n)
}

func runSelectWindow(ctx *CommandContext, ref string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.resolveWindow(ref)
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("window %q not found", ref)}
		}
		mctx.activateWindow(w)
		return commandMutationResult{
			output:          "Switched window\n",
			broadcastLayout: true,
			paneRenders:     activePaneRender(w),
		}
	}))
}

func runNextWindow(ctx *CommandContext) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		mctx.nextWindow()
		return commandMutationResult{
			output:          "Next window\n",
			broadcastLayout: true,
			paneRenders:     activePaneRender(mctx.activeWindow()),
		}
	}))
}

func runPrevWindow(ctx *CommandContext) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		mctx.prevWindow()
		return commandMutationResult{
			output:          "Previous window\n",
			broadcastLayout: true,
			paneRenders:     activePaneRender(mctx.activeWindow()),
		}
	}))
}

func runRenameWindow(ctx *CommandContext, name string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.activeWindow()
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no window")}
		}
		w.Name = name
		return commandMutationResult{
			output:          fmt.Sprintf("Renamed window to %s\n", name),
			broadcastLayout: true,
		}
	}))
}

func runReorderWindow(ctx *CommandContext, from, to int) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		if len(mctx.Windows) == 0 {
			return commandMutationResult{err: fmt.Errorf("no window")}
		}
		if from < 1 || from > len(mctx.Windows) || to < 1 || to > len(mctx.Windows) {
			return commandMutationResult{err: fmt.Errorf("reorder-window: window indices out of range")}
		}
		if !mctx.reorderWindow(from, to) {
			return commandMutationResult{output: "Window order unchanged\n"}
		}
		return commandMutationResult{
			output:          "Reordered window\n",
			broadcastLayout: true,
			paneRenders:     activePaneRender(mctx.activeWindow()),
		}
	}))
}

func runResizeBorder(ctx *CommandContext, x, y, delta int) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		if w := mctx.activeWindow(); w != nil {
			w.ResizeBorder(x, y, delta)
		}
		return commandMutationResult{broadcastLayout: true}
	}))
}

func runResizeActive(ctx *CommandContext, direction string, delta int) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		if w := mctx.activeWindow(); w != nil {
			if w.ActivePane != nil && w.IsLeadPane(w.ActivePane.ID) {
				return commandMutationResult{err: fmt.Errorf("cannot operate on lead pane")}
			}
			w.ResizeActive(direction, delta)
		}
		return commandMutationResult{broadcastLayout: true}
	}))
}

func runResizePane(ctx *CommandContext, actorPaneID uint32, paneRef, direction string, delta int) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		p, w, err := mctx.resolvePaneWindowForActor(actorPaneID, "resize-pane", []string{paneRef})
		if err != nil {
			return commandMutationResult{err: err}
		}
		if w.IsLeadPane(p.ID) {
			return commandMutationResult{err: fmt.Errorf("cannot operate on lead pane")}
		}
		wasZoomed := w.ZoomedPaneID != 0
		if !w.ResizePane(p.ID, direction, delta) {
			if wasZoomed && w.ZoomedPaneID == 0 {
				// ResizePane unzooms before it looks for a border, so the
				// layout changed even though no border moved.
				return commandMutationResult{
					output:          fmt.Sprintf("Unzoomed window; %s was not resized %s (no adjustable border)\n", p.Meta.Name, direction),
					broadcastLayout: true,
				}
			}
			return commandMutationResult{err: fmt.Errorf("resize-pane: %s cannot be resized %s (no adjustable border in that direction, or already at minimum size)", p.Meta.Name, direction)}
		}
		return commandMutationResult{
			output:          fmt.Sprintf("Resized %s %s by %d\n", p.Meta.Name, direction, delta),
			broadcastLayout: true,
		}
	}))
}

func parseEqualizeCommandArgs(args []string) (widths, heights bool, err error) {
	return layoutcmd.ParseEqualizeCommandArgs(args)
}

func runEqualize(ctx *CommandContext, widths, heights bool) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.activeWindow()
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no window")}
		}
		changed := w.Equalize(widths, heights)
		output := "Already equalized\n"
		if changed {
			output = "Equalized layout\n"
		}
		return commandMutationResult{
			output:          output,
			broadcastLayout: changed,
		}
	}))
}

func cmdEqualize(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.Equalize(layoutCommandContext{ctx}, ctx.Args))
}

func runResizeWindow(ctx *CommandContext, cols, rows int) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		layoutH := rows - render.GlobalBarHeight
		for _, w := range mctx.Windows {
			w.Resize(cols, layoutH)
		}
		return commandMutationResult{
			output:          fmt.Sprintf("Resized to %dx%d\n", cols, rows),
			broadcastLayout: true,
		}
	}))
}

func cmdResizeWindow(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.ResizeWindow(layoutCommandContext{ctx}, ctx.Args))
}

func runSetLead(ctx *CommandContext, actorPaneID uint32, paneRef string) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.windowForActor(actorPaneID)
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no session")}
		}
		pane := w.ActivePane
		if paneRef != "" {
			resolved, err := w.ResolvePane(paneRef)
			if err != nil {
				return commandMutationResult{err: err}
			}
			pane = resolved
		}
		if pane == nil {
			return commandMutationResult{err: fmt.Errorf("no active pane")}
		}
		if err := w.SetLead(pane.ID); err != nil {
			return commandMutationResult{err: err}
		}
		return commandMutationResult{
			output:          fmt.Sprintf("Set lead: %s\n", pane.Meta.Name),
			broadcastLayout: true,
		}
	}))
}

func cmdSetLead(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.SetLead(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runUnsetLead(ctx *CommandContext, actorPaneID uint32) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.windowForActor(actorPaneID)
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no session")}
		}
		if err := w.UnsetLead(); err != nil {
			return commandMutationResult{err: err}
		}
		return commandMutationResult{
			output:          "Lead cleared\n",
			broadcastLayout: true,
		}
	}))
}

func cmdUnsetLead(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.UnsetLead(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}

func runToggleLead(ctx *CommandContext, actorPaneID uint32) commandpkg.Result {
	return toCommandResult(ctx.Sess.enqueueCommandMutationContext(ctx.context(), func(mctx *MutationContext) commandMutationResult {
		w := mctx.windowForActor(actorPaneID)
		if w == nil {
			return commandMutationResult{err: fmt.Errorf("no session")}
		}
		if w.ActivePane == nil {
			return commandMutationResult{err: fmt.Errorf("no active pane")}
		}
		if w.IsLeadPane(w.ActivePane.ID) {
			if err := w.UnsetLead(); err != nil {
				return commandMutationResult{err: err}
			}
			return commandMutationResult{
				output:          "Lead cleared\n",
				broadcastLayout: true,
			}
		}
		if err := w.SetLead(w.ActivePane.ID); err != nil {
			return commandMutationResult{err: err}
		}
		return commandMutationResult{
			output:          fmt.Sprintf("Set lead: %s\n", w.ActivePane.Meta.Name),
			broadcastLayout: true,
		}
	}))
}

func cmdToggleLead(ctx *CommandContext) {
	ctx.applyCommandResult(layoutcmd.ToggleLead(layoutCommandContext{ctx}, ctx.ActorPaneID, ctx.Args))
}
