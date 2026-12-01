package main

import (
	"crypto/rand"
	"fmt"
	"log"
	"sync"
	"time"
)

// Job — фоновая генерация дорожной карты (порт roadmapJobs из routes/ai.js).
type Job struct {
	ID          string
	OwnerID     string
	PedagogueID string
	Status      string // running | complete | failed
	Result      map[string]any
}

type JobRegistry struct {
	mu      sync.Mutex
	jobs    map[string]*Job
	running map[string]*Job // по pedagogueId
}

func newJobRegistry() *JobRegistry {
	return &JobRegistry{jobs: map[string]*Job{}, running: map[string]*Job{}}
}

type enqueueOutcome int

const (
	enqueueStarted enqueueOutcome = iota
	enqueueAlreadyRunning
	enqueueConflict
	enqueueOverloaded
)

func (jr *JobRegistry) enqueue(ownerID, pedagogueID string, task func() (map[string]any, error)) (string, enqueueOutcome) {
	jr.mu.Lock()
	if active, ok := jr.running[pedagogueID]; ok {
		if active.OwnerID != ownerID {
			jr.mu.Unlock()
			return "", enqueueConflict
		}
		id := active.ID
		jr.mu.Unlock()
		return id, enqueueAlreadyRunning
	}
	if len(jr.running) >= 12 {
		jr.mu.Unlock()
		return "", enqueueOverloaded
	}
	job := &Job{ID: newUUID(), OwnerID: ownerID, PedagogueID: pedagogueID, Status: "running"}
	jr.jobs[job.ID] = job
	jr.running[pedagogueID] = job
	jr.mu.Unlock()

	go func() {
		result, err := task()
		jr.mu.Lock()
		if err != nil {
			job.Status = "failed"
			log.Printf("[roadmap generation] %v", err)
		} else {
			job.Status = "complete"
			job.Result = result
		}
		delete(jr.running, pedagogueID)
		jr.mu.Unlock()
		time.AfterFunc(5*time.Minute, func() {
			jr.mu.Lock()
			delete(jr.jobs, job.ID)
			jr.mu.Unlock()
		})
	}()
	return job.ID, enqueueStarted
}

func (jr *JobRegistry) get(id string) *Job {
	jr.mu.Lock()
	defer jr.mu.Unlock()
	return jr.jobs[id]
}

func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// rateLimiter — простое скользящее окно по ключу (порт express-rate-limit
// для маршрута построения карты: 6 запросов в минуту).
type rateLimiter struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	limit  int
	window time.Duration
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{hits: map[string][]time.Time{}, limit: 6, window: time.Minute}
}

func (rl *rateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	kept := rl.hits[key][:0]
	for _, t := range rl.hits[key] {
		if now.Sub(t) < rl.window {
			kept = append(kept, t)
		}
	}
	if len(kept) >= rl.limit {
		rl.hits[key] = kept
		return false
	}
	kept = append(kept, now)
	rl.hits[key] = kept
	return true
}
