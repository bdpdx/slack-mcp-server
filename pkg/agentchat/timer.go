package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

const maxTimers = 50

// TimerRequest has no target agent. A timer belongs to the listener's home.
type TimerRequest struct {
	Action   string        `json:"action"`
	Project  string        `json:"project,omitempty"`
	Name     string        `json:"name,omitempty"`
	Text     string        `json:"text,omitempty"`
	Schedule TimerSchedule `json:"schedule,omitempty"`
}

type TimerStatus struct {
	Project  string        `json:"project"`
	Name     string        `json:"name"`
	Text     string        `json:"text"`
	Schedule TimerSchedule `json:"schedule"`
	Next     time.Time     `json:"next"`
	Last     *time.Time    `json:"last,omitempty"`
	Reason   string        `json:"reason,omitempty"`
}

func validTimerText(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= 2000
}

func (r TimerRequest) validate() error {
	if err := ValidateProjectName(r.Project); err != nil {
		return err
	}
	if r.Action != "add" && (r.Text != "" || r.Schedule != (TimerSchedule{})) {
		return errors.New("only timer add accepts text and a schedule")
	}
	if r.Action == "list" {
		if r.Name != "" || (r.Project != "" && !projectName.MatchString(r.Project)) {
			return errors.New("timer list accepts only a project filter")
		}
		return nil
	}
	if !projectName.MatchString(r.Project) || !agentName.MatchString(r.Name) {
		return errors.New("a valid project and timer name are required")
	}
	switch r.Action {
	case "remove":
		return nil
	case "add":
		if !validTimerText(r.Text) {
			return errors.New("a timer needs nonblank text of at most 2000 characters")
		}
		return r.Schedule.validate()
	}
	return errors.New("unknown timer action")
}

// A generation distinguishes even an identical replacement made during a push.
type timerRecord struct {
	TimerStatus
	Generation string `json:"generation"`
}

type timerFile map[string]timerRecord

func timerPath(stateFile string) string {
	return filepath.Join(filepath.Dir(stateFile), "timers.json")
}

// Only the listener writes this file. It serializes read-modify-write under
// l.mu and loads it separately from State so a broken file can't prevent
// startup or be overwritten by a registration or an older listener.
func readTimers(stateFile string) (timerFile, error) {
	data, err := os.ReadFile(timerPath(stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return timerFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	var timers timerFile
	if err := json.Unmarshal(data, &timers); err != nil {
		return nil, fmt.Errorf("parsing timers.json: %w", err)
	}
	if timers == nil || len(timers) > maxTimers {
		return nil, errors.New("invalid timers.json")
	}
	for key, t := range timers {
		if !projectName.MatchString(t.Project) || !agentName.MatchString(t.Name) || key != t.Project+"/"+t.Name ||
			!validTimerText(t.Text) || t.Next.IsZero() || t.Generation == "" || t.Schedule.validate() != nil {
			return nil, errors.New("invalid timer in timers.json")
		}
	}
	return timers, nil
}

func (timers timerFile) save(stateFile string) error {
	data, err := json.MarshalIndent(timers, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp always creates a fresh 0600 file, even after an interrupted save.
	f, err := os.CreateTemp(filepath.Dir(stateFile), ".timers-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), timerPath(stateFile))
}

func (timers timerFile) list(project string, now time.Time) []TimerStatus {
	var rows []TimerStatus
	for _, key := range slices.Sorted(maps.Keys(timers)) {
		t := timers[key]
		if project == "" || t.Project == project {
			if !t.Next.After(now) && t.Reason == "" {
				t.Reason = "pending delivery"
			}
			rows = append(rows, t.TimerStatus)
		}
	}
	return rows
}

func offlineTimers(stateFile, project string, now time.Time) ([]TimerStatus, error) {
	timers, err := readTimers(stateFile)
	if err != nil {
		return nil, err
	}
	rows := timers.list(project, now)
	for i := range rows {
		if !rows[i].Next.After(now) {
			rows[i].Reason = "no session"
		}
	}
	return rows, nil
}

func (l *Listener) loadTimers() (timerFile, error) {
	timers, err := readTimers(l.StateFile)
	if err != nil {
		l.Log.Error("reading timers failed", zap.Error(err))
	}
	return timers, err
}

func (l *Listener) timerControl(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Timer == nil {
		return ControlResponse{Error: "missing timer request"}
	}
	r := *req.Timer
	now := l.Now()
	if err := r.validate(); err != nil {
		return ControlResponse{Error: err.Error()}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	timers, err := l.loadTimers()
	if err != nil {
		return ControlResponse{Error: err.Error()}
	}
	if r.Action == "list" {
		return ControlResponse{OK: true, Timers: timers.list(r.Project, now)}
	}
	if l.closing || ctx.Err() != nil {
		return ControlResponse{Error: "listener closing"}
	}
	if req.SessionID == "" || l.state.Cohort[cohortKey(req.SessionID, r.Project)] == nil {
		return ControlResponse{Error: "this session is not registered in " + r.Project}
	}
	key := r.Project + "/" + r.Name
	_, exists := timers[key]
	resp := ControlResponse{OK: true}
	if r.Action == "remove" {
		if !exists {
			return ControlResponse{Error: "no such timer"}
		}
		delete(timers, key)
	} else {
		if !exists && len(timers) >= maxTimers {
			return ControlResponse{Error: "at most 50 timers per home"}
		}
		next, err := r.Schedule.first(now)
		if err != nil {
			return ControlResponse{Error: err.Error()}
		}
		status := TimerStatus{Project: r.Project, Name: r.Name, Text: r.Text, Schedule: r.Schedule, Next: next}
		timers[key] = timerRecord{TimerStatus: status, Generation: uuid.NewString()}
		resp.Timers = []TimerStatus{status}
	}
	if err := timers.save(l.StateFile); err != nil {
		return ControlResponse{Error: fmt.Sprintf("saving timers: %v", err)}
	}
	return resp
}
