package crawler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"search-engine/pkg/engine"
)

type Job struct {
	ID        string     `json:"id"`
	Index     string     `json:"index"`
	Options   Options    `json:"options"`
	Status    string     `json:"status"`
	Progress  Progress   `json:"progress"`
	Error     string     `json:"error,omitempty"`
	Created   time.Time  `json:"created"`
	Completed *time.Time `json:"completed,omitempty"`
}

type Jobs struct {
	engine  *engine.Engine
	policy  Policy
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	queue   chan string
	items   map[string]Job
	running map[string]context.CancelFunc
	workers sync.WaitGroup
}

func NewJobs(parent context.Context, e *engine.Engine, p Policy, workers int) (*Jobs, error) {
	if workers < 1 || workers > 8 {
		return nil, engine.ErrInvalid
	}
	if err := ValidatePolicy(p); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	j := &Jobs{engine: e, policy: p, ctx: ctx, cancel: cancel, queue: make(chan string, 32), items: map[string]Job{}, running: map[string]context.CancelFunc{}}
	state, err := e.State("crawl")
	if err != nil {
		cancel()
		return nil, err
	}
	for id, b := range state {
		var job Job
		if err = json.Unmarshal(b, &job); err != nil {
			cancel()
			return nil, err
		}
		if job.Status == "running" || job.Status == "queued" {
			now := time.Now().UTC()
			job.Completed = &now
			job.Status = "interrupted"
			if err = j.persist(job); err != nil {
				cancel()
				return nil, err
			}
		}
		j.items[id] = job
	}
	for range workers {
		j.workers.Go(j.worker)
	}
	return j, nil
}

func (j *Jobs) Close() { j.cancel(); j.workers.Wait() }

func (j *Jobs) persist(job Job) error {
	raw, err := json.Marshal(job)
	if err != nil {
		return err
	}
	if err = j.engine.SaveState("crawl", job.ID, raw); err != nil {
		return err
	}
	j.items[job.ID] = job
	return nil
}

func (j *Jobs) Start(ctx context.Context, id string, o Options) (Job, error) {
	if err := Validate(&o, j.policy); err != nil {
		return Job{}, err
	}
	if _, err := j.engine.Index(ctx, id); err != nil {
		return Job{}, err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return Job{}, err
	}
	job := Job{ID: hex.EncodeToString(token[:]), Index: id, Options: o, Status: "queued", Created: time.Now().UTC()}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ctx.Err() != nil {
		return Job{}, j.ctx.Err()
	}
	if len(j.queue) == cap(j.queue) {
		return Job{}, fmt.Errorf("%w: crawl queue is full", engine.ErrLimit)
	}
	if len(j.items) >= 1000 {
		var oldest Job
		for _, candidate := range j.items {
			if candidate.Completed != nil && (oldest.ID == "" || candidate.Created.Before(oldest.Created)) {
				oldest = candidate
			}
		}
		if oldest.ID == "" {
			return Job{}, engine.ErrLimit
		}
		if err := j.engine.SaveState("crawl", oldest.ID, nil); err != nil {
			return Job{}, err
		}
		delete(j.items, oldest.ID)
	}
	if err := j.persist(job); err != nil {
		return Job{}, err
	}
	j.queue <- job.ID
	return job, nil
}

func cloneJob(job Job) Job {
	job.Progress.Errors = slices.Clone(job.Progress.Errors)
	job.Options.Include = slices.Clone(job.Options.Include)
	job.Options.Exclude = slices.Clone(job.Options.Exclude)
	if job.Completed != nil {
		value := *job.Completed
		job.Completed = &value
	}
	return job
}

func (j *Jobs) Get(id string) (Job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	job, ok := j.items[id]
	if !ok {
		return Job{}, engine.ErrNotFound
	}
	return cloneJob(job), nil
}

func (j *Jobs) List() []Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	result := make([]Job, 0, len(j.items))
	for _, job := range j.items {
		result = append(result, cloneJob(job))
	}
	slices.SortFunc(result, func(a, b Job) int { return b.Created.Compare(a.Created) })
	return result
}

func (j *Jobs) Cancel(id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	job, ok := j.items[id]
	if !ok {
		return engine.ErrNotFound
	}
	if job.Status != "queued" && job.Status != "running" {
		return engine.ErrConflict
	}
	now := time.Now().UTC()
	job.Status = "cancelled"
	job.Completed = &now
	if err := j.persist(job); err != nil {
		return err
	}
	if cancel := j.running[id]; cancel != nil {
		cancel()
	}
	return nil
}

func (j *Jobs) worker() {
	for j.ctx.Err() == nil {
		select {
		case <-j.ctx.Done():
			return
		case id := <-j.queue:
			j.run(id)
		}
	}
}

func (j *Jobs) run(id string) {
	j.mu.Lock()
	job := j.items[id]
	if job.Status != "queued" || j.ctx.Err() != nil {
		j.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(j.ctx, 15*time.Minute)
	defer cancel()
	job.Status = "running"
	if err := j.persist(job); err != nil {
		j.mu.Unlock()
		return
	}
	j.running[id] = cancel
	j.mu.Unlock()
	err := Crawl(ctx, j.engine, job.Index, job.Options, j.policy, func(progress Progress) error {
		j.mu.Lock()
		defer j.mu.Unlock()
		current := j.items[id]
		if current.Status != "running" {
			return context.Canceled
		}
		current.Progress = progress
		current.Progress.Errors = slices.Clone(progress.Errors)
		return j.persist(current)
	})
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.running, id)
	job = j.items[id]
	if job.Status != "running" {
		return
	}
	now := time.Now().UTC()
	job.Completed = &now
	switch {
	case j.ctx.Err() != nil:
		job.Status = "interrupted"
	case err == nil:
		job.Status = "completed"
	case errors.Is(err, context.Canceled):
		job.Status = "cancelled"
	default:
		job.Status = "failed"
		job.Error = err.Error()
	}
	if err := j.persist(job); err != nil {
		job.Status = "failed"
		job.Error = "could not persist job completion"
		j.items[id] = job
	}
}
