package app

import (
	"context"
	"errors"
	"os"
	"slices"
)

type zCodeOutcome struct {
	index  int
	report string
	tree   string
	err    error
}

func (t zCodeTask) work(ctx context.Context, g *zCodeGit, prompt string, j zCodeJob, i int) (out zCodeOutcome) {
	out.index = i
	dir := t.directory
	if g != nil {
		dir, out.err = g.worktree(ctx, i)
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
	mergeIndex             int
	next, running, pending int
	shared                 bool

	lead, report            bool
	reportsUsed, dispatches int
	view                    []zCodeJob // exact session states the lead saw when planning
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
	g, err := newZCodeGit(s.ctx, s.directory)
	if err != nil {
		return err
	}
	if g != nil {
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
	for s.next < len(s.slots) && s.ctx.Err() == nil {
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
		prompt := s.prompt(s.result, &job, 0)
		go func() { s.done <- s.work(slot.ctx, slot.git, prompt, job, i) }()
	}
}

func (s *zCodeScheduler) finish(out zCodeOutcome) {
	i := out.index
	slot := s.slots[i]
	err := out.err
	if slot.ctx.Err() != nil {
		err = slot.ctx.Err()
	} else if slot.tree != "" && err == nil {
		err = slot.git.apply(slot.ctx, slot.tree)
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
	s.report = true
	j := &s.result.jobs[i]
	switch {
	case err == nil:
		j.Report = out.report
		s.emit(i, "done")
	case errors.Is(err, context.Canceled):
		j.Report = localize(s.language, "已停止")
		s.emit(i, "stopped")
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

// User requests always get a turn. Count automatic wake-ups, not individual
// jobs. Reserve the last permitted wake-up for reviewing all outstanding work.
func (s *zCodeScheduler) startLead() {
	if s.lead || s.shared || s.ctx.Err() != nil {
		return
	}
	extra, _ := s.inbox.read(0, false)
	if s.dispatches == 0 || len(extra) > len(s.result.additions) {
		s.reportsUsed = 0
	} else if s.report && (s.reports == 0 || s.reportsUsed+1 < s.reports || s.pending == 0) {
		s.reportsUsed++
	} else {
		return
	}
	s.result.additions = extra
	s.lead, s.report = true, false
	s.view = slices.Clone(s.result.jobs)
	s.progress(zCodeEvent{index: -1, accepted: len(extra), job: zCodeJob{Round: s.dispatches + 1}})
	prompt := s.prompt(s.result, nil, s.reportsUsed)
	s.result.answer = ""
	go func() {
		reply, err := s.call(s.ctx, s.agents[0], s.directory, prompt, 0)
		s.done <- zCodeOutcome{index: -1, report: reply, err: err}
	}()
}

func (s *zCodeScheduler) accept(reply string) (bool, error) {
	if extra, _ := s.inbox.read(0, false); len(extra) > len(s.result.additions) {
		// Reconsider a not-yet-dispatched plan with the new instructions.
		// Retain any plain answer as context for the next call only.
		s.result.answer = zCodeLimit(s.clean(zCodePublicText(reply)), 8192)
		return false, nil
	}
	if len(s.agents) > 1 {
		batch, err := s.plan(reply, s.view, s.dispatches+1)
		if err != nil {
			return false, err
		}
		if len(batch) > 0 {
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
	if !isZCodeDir(s.directory) {
		return errors.New("项目目录不可用，请重新选择")
	}
	if len(s.agents) == 0 {
		return errors.New("请至少选择一个CLI")
	}
	for s.ctx.Err() == nil {
		s.merge()
		s.startLead()
		s.startWorkers()
		if !s.lead && s.running == 0 {
			continue
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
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
				s.view = nil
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
				s.report = true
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &zCodeScheduler{
		zCodeTask: t, ctx: ctx, progress: progress,
		done: make(chan zCodeOutcome), wake: make(chan struct{}, 1),
		trees: make(map[*zCodeGit]int),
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
	return s.result, err
}
