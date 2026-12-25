package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"
)

type zCodeOutcome struct {
	index  int
	report string
	tree   string
	err    error
}

func (t zCodeTask) work(ctx context.Context, g *zCodeGit, workerRoot string, prompt zCodePrompt, j zCodeJob, i int) (out zCodeOutcome) {
	out.index = i
	dir := t.directory
	if g != nil {
		dir, out.err = g.worktree(ctx, strconv.Itoa(i), filepath.Join(workerRoot, "job-"+strconv.Itoa(j.Session-1)), g.tree)
		if dir != "" {
			defer func() {
				if err := g.remove(dir); err != nil {
					out.err = err
				}
			}()
		}
		if out.err != nil {
			return out
		}
	}
	a, _ := t.worker(j.Agent)
	out.report, out.err = t.call(ctx, a, dir, prompt, j.Session)
	if out.err == nil {
		out.report = zCodeLimit(t.clean(out.report), 8192)
		if g != nil {
			out.tree, out.err = g.changes(ctx, dir, i)
		}
	}
	return out
}

type zCodeSlot struct {
	ctx    context.Context
	cancel context.CancelFunc
	git    *zCodeGit
	tree   string
}

// A single event loop owns the job list and the project directory. Only
// detached worktrees may run alongside the lead. Never apply a patch while
// the lead is reading or editing the project.
type zCodeScheduler struct {
	zCodeTask
	ctx                    context.Context
	progress               func(zCodeEvent)
	done                   chan zCodeOutcome
	wake                   chan struct{}
	result                 zCodeResult
	slots                  []zCodeSlot
	trees                  map[*zCodeGit]int
	worktrees              sync.Mutex
	mergeIndex             int
	next, running, pending int
	shared                 bool

	started, lead, report, replan bool
	reportAt                      time.Time
	workerRoot                    string
	sent                          int
	workerSent                    map[int]int
	details                       []int
	read                          map[int]bool
	reportsUsed, dispatches       int
	view                          []zCodeJob // exact session states the lead saw when planning
}

func (s *zCodeScheduler) emit(i int, state string) {
	j := &s.result.jobs[i]
	j.State = state
	event := zCodeEvent{index: i, job: *j}
	if j.pending() {
		cancel, wake := s.slots[i].cancel, s.wake
		event.cancel = func() {
			cancel()
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
	s.progress(event)
}

func (s *zCodeScheduler) enqueue(batch []zCodeJob) error {
	g, err := newZCodeGit(s.ctx, s.directory, &s.worktrees)
	if err != nil {
		return err
	}
	if g != nil {
		// Keep the path stable for CLIs which scope a session to its cwd.
		// A fresh detached worktree is still checked out on every dispatch.
		if s.workerRoot == "" {
			s.workerRoot, err = os.MkdirTemp(filepath.Dir(g.temp), "sshsail-workers-*")
			if err != nil {
				os.RemoveAll(g.temp)
				return errZCodeTree
			}
		}
		s.trees[g] = len(batch)
	}
	s.dispatches++
	s.pending += len(batch)
	for _, j := range batch {
		child, cancel := context.WithCancel(s.ctx)
		j.Isolated = g != nil
		s.slots = append(s.slots, zCodeSlot{ctx: child, cancel: cancel, git: g})
		s.result.jobs = append(s.result.jobs, j)
		s.emit(len(s.slots)-1, "queued")
	}
	return nil
}

func (s *zCodeScheduler) startWorkers() {
	for s.next < len(s.slots) && s.ctx.Err() == nil && !s.live.limited() {
		i := s.next
		slot, job := s.slots[i], s.result.jobs[i]
		if job.State != "queued" {
			s.next++
			continue
		}
		if slot.ctx.Err() != nil {
			s.finish(zCodeOutcome{index: i, err: context.Canceled})
			continue
		}
		if s.shared || (s.parallel > 0 && s.running >= s.parallel) || (slot.git == nil && (s.lead || s.running != 0)) {
			return
		}
		s.next++
		s.running++
		s.shared = slot.git == nil
		s.emit(i, "running")
		prompt := s.prompt(&job)
		s.workerSent[job.Session] = len(s.result.additions)
		go func() { s.done <- s.work(slot.ctx, slot.git, s.workerRoot, prompt, job, i) }()
	}
}

func (s *zCodeScheduler) finish(out zCodeOutcome) {
	i := out.index
	slot := s.slots[i]
	err := out.err
	if slot.ctx.Err() != nil {
		err = slot.ctx.Err()
	} else if slot.tree != "" && err == nil {
		err = s.integrate(i)
		if err != nil && slot.ctx.Err() != nil {
			err = slot.ctx.Err()
		}
	}
	slot.cancel()
	if g := slot.git; g != nil {
		s.trees[g]--
		if s.trees[g] == 0 {
			os.RemoveAll(g.temp)
			delete(s.trees, g)
		}
	}
	s.pending--
	s.notifyReport()
	j := &s.result.jobs[i]
	switch {
	case err == nil:
		j.Report = out.report
		s.emit(i, "done")
	case errors.Is(err, context.Canceled):
		j.Report = localize(s.language, "已停止")
		s.emit(i, "stopped")
	case errors.Is(err, errZCodeDeferred):
		j.Report = localize(s.language, err.Error())
		s.emit(i, "deferred")
	default:
		j.Report = localize(s.language, aiFailureMessage(err))
		s.emit(i, "failed")
	}
	s.slots[i] = zCodeSlot{}
}

// A child can report before its changes are applied. Preserve assignment
// order for overlapping files, without blocking independent CLI execution.
func (s *zCodeScheduler) merge() {
	for !s.lead && s.mergeIndex < len(s.slots) {
		i := s.mergeIndex
		j := s.result.jobs[i]
		if j.State == "ready" {
			s.finish(zCodeOutcome{index: i, report: j.Report})
		} else if j.pending() {
			return
		}
		s.mergeIndex++
	}
}

// Batch adjacent completions without delaying the final report or user input.
// The deadline is anchored to the first report, so a busy queue can't starve
// the lead while another worker is waiting for a follow-up.
func (s *zCodeScheduler) notifyReport() {
	if !s.report {
		s.reportAt = time.Now().Add(350 * time.Millisecond)
	}
	s.report = true
}

func (s *zCodeScheduler) startLead() <-chan time.Time {
	if s.lead || s.shared || s.ctx.Err() != nil {
		return nil
	}
	extra, _ := s.inbox.read(0, false)
	if !s.started || len(extra) > len(s.result.additions) {
		s.reportsUsed = 0
		s.details = nil
	} else if len(s.details) == 0 {
		if !s.report || s.reports > 0 && s.reportsUsed+1 >= s.reports && s.pending != 0 {
			return nil
		}
		if wait := time.Until(s.reportAt); s.pending > 0 && wait > 0 {
			return time.After(wait)
		}
		s.reportsUsed++
	}
	s.result.additions = extra
	s.lead, s.report = true, false
	s.progress(zCodeEvent{index: -1, accepted: len(extra), job: zCodeJob{Round: s.dispatches + 1}})
	prompt := s.prompt(nil)
	s.sent, s.started, s.replan = len(extra), true, false
	s.view = slices.Clone(s.result.jobs)
	s.result.answer = ""
	go func() {
		reply, err := s.call(s.ctx, s.agents[0], s.directory, prompt, 0)
		s.done <- zCodeOutcome{index: -1, report: reply, err: err}
	}()
	return nil
}

func (s *zCodeScheduler) accept(reply string) (bool, error) {
	if extra, _ := s.inbox.read(0, false); len(extra) > len(s.result.additions) {
		// Reconsider a not-yet-dispatched plan with the new instructions.
		// Retain any plain answer as context for the next call only.
		s.replan = true
		s.result.answer = zCodeLimit(s.clean(zCodePublicText(reply)), 8192)
		return false, nil
	}
	if len(s.agents) > 1 {
		action, err := zDecodeAction(reply)
		if err != nil {
			return false, err
		}
		if action.Action == "read" {
			if action.Tasks != nil || len(action.Reports) == 0 || len(action.Reports) > zMaxReads || len(s.details) > 0 {
				return false, errZCodePlan
			}
			for _, id := range action.Reports {
				if id < 1 || id > len(s.view) || s.view[id-1].Report == "" || s.read[id] {
					return false, errZCodePlan
				}
				s.read[id] = true
			}
			s.details = action.Reports
			return false, nil
		}
		s.details = nil
		batch, err := s.assign(action, s.view, s.dispatches+1)
		if err != nil {
			return false, err
		}
		if len(batch) > 0 {
			if s.live.limited() {
				return false, nil
			}
			if s.reports > 0 && s.reportsUsed >= s.reports {
				return false, errZCodeReports
			}
			return false, s.enqueue(batch)
		}
	}
	// A partial response must not end the run before the lead has seen the
	// last completion, even if it arrived during this CLI invocation.
	if s.pending > 0 || s.report {
		return false, nil
	}
	_, closed := s.inbox.read(len(s.result.additions), true)
	if closed {
		s.result.answer = zCodeLimit(s.clean(reply), 64<<10)
	}
	return closed, nil
}

func (s *zCodeScheduler) loop() error {
	if s.defaultDir && s.ctx.Err() == nil {
		if err := os.MkdirAll(s.directory, 0700); err != nil {
			return errors.New("无法打开ZCode工作目录")
		}
		if st, err := os.Lstat(s.directory); err != nil || !st.IsDir() {
			return errors.New("无法打开ZCode工作目录")
		}
	}
	if !isZCodeDir(s.directory) {
		return errors.New("项目目录不可用，请重新选择")
	}
	if len(s.agents) == 0 {
		return errors.New("请至少选择一个CLI")
	}
	for s.ctx.Err() == nil {
		s.merge()
		var timer <-chan time.Time
		if s.live.limited() {
			// A completed reply is still useful. Drain submitted calls and
			// apply their successful edits, but never start another CLI turn.
			if !s.lead && s.running == 0 {
				return errZTokenLimit
			}
		} else {
			timer = s.startLead()
			s.startWorkers()
		}
		if !s.lead && s.running == 0 {
			continue
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-timer:
		case <-s.wake:
			for i := s.mergeIndex; i < len(s.slots); i++ {
				state := s.result.jobs[i].State
				if (state == "queued" || state == "ready") && s.slots[i].ctx.Err() != nil {
					s.finish(zCodeOutcome{index: i, err: context.Canceled})
				}
			}
		case out := <-s.done:
			if out.index < 0 {
				s.lead = false
				if out.err != nil {
					return out.err
				}
				s.merge()
				closed, err := s.accept(out.report)
				if closed || err != nil {
					return err
				}
				continue
			}
			s.running--
			s.shared = false
			if errors.Is(out.err, errZCodeCleanup) {
				return out.err
			}
			if out.tree != "" && out.err == nil {
				s.slots[out.index].tree = out.tree
				s.result.jobs[out.index].Report = out.report
				s.notifyReport()
				s.emit(out.index, "ready")
				continue
			}
			s.finish(out)
		}
	}
	return s.ctx.Err()
}

func (t zCodeTask) run(ctx context.Context, progress func(zCodeEvent)) (zCodeResult, error) {
	if t.inbox == nil {
		t.inbox = &zCodeInbox{}
	}
	if t.tokenLimit > 0 {
		if t.live == nil {
			t.live = &zCodeLive{start: time.Now()}
		}
		t.live.mu.Lock()
		t.live.limit = t.tokenLimit
		t.live.record.Limit = t.tokenLimit
		t.live.mu.Unlock()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &zCodeScheduler{
		zCodeTask: t, ctx: ctx, progress: progress,
		done: make(chan zCodeOutcome), wake: make(chan struct{}, 1),
		trees:      make(map[*zCodeGit]int),
		workerSent: make(map[int]int), read: make(map[int]bool),
	}
	t.inbox.mu.Lock()
	t.inbox.wake = s.wake
	t.inbox.mu.Unlock()
	err := s.loop()
	t.inbox.mu.Lock()
	t.inbox.closed = true
	s.result.additions = slices.Clone(t.inbox.text)
	t.inbox.mu.Unlock()
	// Wait for process exit and worktree deregistration before deleting any
	// snapshot. A canceled task must not apply late results.
	cancel()
	for s.running > 0 || s.lead {
		out := <-s.done
		if out.index < 0 {
			s.lead = false
		} else {
			s.running--
		}
		if errors.Is(out.err, errZCodeCleanup) {
			err = out.err
		}
	}
	for i, j := range s.result.jobs {
		if j.pending() {
			s.finish(zCodeOutcome{index: i, err: context.Canceled})
		}
	}
	if s.workerRoot != "" {
		os.RemoveAll(s.workerRoot)
	}
	return s.result, err
}
