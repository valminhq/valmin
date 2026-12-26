package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// The step types a chain may contain.
const (
	StepCommand    = "command"
	StepWait       = "wait"
	StepWaitFor    = "wait_for"
	StepBackup     = "backup"
	StepStop       = "stop"
	StepStart      = "start"
	StepRestart    = "restart"
	StepGameUpdate = "game_update"
	// StepTestUpdate tests a game update on a copy of the server, for a scheduled update step
	// after it to apply.
	StepTestUpdate = "test_update"
	// StepJob submits a job the code that builds the chain supplies. No request can name it.
	StepJob = "job"
)

// Bounds of a chain.
const (
	MaxChainSteps  = 20
	MaxWaitSeconds = 3600
	// MaxPlayerWaitMinutes bounds how long SubmitAfterPlayers waits for players to leave.
	MaxPlayerWaitMinutes = MaxWaitSeconds / 60
)

// ChainStep is one step of a chain. Command applies to StepCommand. Seconds applies to StepWait
// and, as the longest wait, to StepWaitFor, which also takes a Condition.
type ChainStep struct {
	Type      string `json:"type"`
	Command   string `json:"command,omitempty"`
	Seconds   int    `json:"seconds,omitempty"`
	Condition string `json:"condition,omitempty"`
	// MustSend makes a command step fail instead of being skipped. Set only by code that builds
	// a chain itself, never read from a request.
	MustSend bool `json:"-"`
	// Trigger names the backup trigger of a backup step. Set only by code that builds a chain
	// itself, never read from a request.
	Trigger string `json:"-"`
	// Keep records a backup step's archive as one the operator keeps. Set only by code that builds a
	// chain itself, never read from a request.
	Keep bool `json:"-"`
	// RequireSave fails a stop step whose server stopped without confirming its world was saved,
	// so nothing after it acts on that world. Set only by code that builds a chain itself.
	RequireSave bool `json:"-"`
	// Confirmed lets a game_update step update a modded server: a person confirmed it. Set only
	// by code that builds a chain itself, never read from a request.
	Confirmed bool `json:"-"`
	// AllowNewWorld lets a start or game_update step put a game on a world it cannot read: an
	// administrator confirmed it. Set only by code that builds a chain itself, never read from a request,
	// so no schedule can carry it.
	AllowNewWorld bool `json:"-"`
	// Job submits a StepJob step's job against the instance as it is when the step runs, and
	// Label names the step in the chain's progress. Set only by code that builds a chain itself.
	Job   func(ctx context.Context, inst *store.Instance) (*store.Job, error) `json:"-"`
	Label string                                                              `json:"-"`
	// OnlyIf lists conditions that must all hold when the step's turn comes; otherwise the step
	// is skipped.
	OnlyIf []string `json:"only_if,omitempty"`
	// UpdateMods puts a test_update step's pending mod updates on the copy, to be applied with
	// the game.
	UpdateMods bool `json:"update_mods,omitempty"`
}

// ChainPayload is what a chain schedule stores and a chain job records.
type ChainPayload struct {
	Steps []ChainStep `json:"steps"`
}

// PlayerWarning is the line said to players when steps wait up to left for them to leave.
func PlayerWarning(steps []ChainStep, left time.Duration) string {
	action := "goes down for maintenance"
	if len(steps) == 1 {
		switch steps[0].Type {
		case StepRestart:
			action = "restarts"
		case StepBackup:
			action = "restarts for a backup"
		case StepStop:
			action = "stops"
		case StepGameUpdate:
			action = "restarts for a game update"
		}
	}
	return fmt.Sprintf("The server %s when all players have left, or in %s at the latest.",
		action, SpokenDuration(left))
}

// SpokenDuration is d rounded up to whole minutes, or whole hours when it is a multiple of one,
// as players read it.
func SpokenDuration(d time.Duration) string {
	n, unit := int((d+time.Minute-1)/time.Minute), "minute"
	if n%60 == 0 {
		n, unit = n/60, "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// finalWarning is how long before a tested update's wait for players ends that they are warned
// again.
const finalWarning = 5 * time.Minute

// TestedUpdateSteps is the run of an Update the game schedule: test the update on a copy, with
// the pending mod updates when updateMods, and apply it only if the test passed. A wait above
// zero, at most MaxWaitSeconds, warns a running server's players after a clean test and gives
// them that long to leave, warning them again finalWarning before the end; on a stopped server
// those steps are skipped.
func TestedUpdateSteps(updateMods bool, wait time.Duration) []ChainStep {
	passed := []string{ConditionUpdateTestPassed}
	steps := []ChainStep{{Type: StepTestUpdate, UpdateMods: updateMods}}
	warn := func(left time.Duration) ChainStep {
		line := PlayerWarning([]ChainStep{{Type: StepGameUpdate}}, left)
		return ChainStep{Type: StepCommand, Command: "say " + line, OnlyIf: passed}
	}
	waitFor := func(d time.Duration) ChainStep {
		return ChainStep{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: int(d / time.Second), OnlyIf: passed}
	}
	if wait = min(wait, MaxWaitSeconds*time.Second); wait >= time.Second {
		steps = append(steps, warn(wait))
		if wait > finalWarning {
			steps = append(steps, waitFor(wait-finalWarning), warn(finalWarning))
			wait = finalWarning
		}
		steps = append(steps, waitFor(wait))
	}
	return append(steps, ChainStep{Type: StepGameUpdate, OnlyIf: passed})
}

// ParseChainPayload reads the steps out of a chain schedule's stored payload.
func ParseChainPayload(raw string) ([]ChainStep, error) {
	var p ChainPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("decode chain payload: %w", err)
	}
	return p.Steps, nil
}

// The reasons a step list is refused, named as the API's field codes are.
const (
	ProblemRequired   = "required"
	ProblemInvalid    = "invalid"
	ProblemOutOfRange = "out_of_range"
)

// StepProblem is one reason a step list is refused, against the field that carries it.
type StepProblem struct {
	Field   string
	Reason  string
	Message string
}

// ValidateSteps checks a step list and trims each command in place. It returns every problem
// found, so a client can show them all at once.
func ValidateSteps(steps []ChainStep) []StepProblem {
	if len(steps) == 0 {
		return []StepProblem{{"steps", ProblemRequired, "A chain needs at least one step."}}
	}
	if len(steps) > MaxChainSteps {
		return []StepProblem{{
			"steps", ProblemOutOfRange, fmt.Sprintf("A chain has at most %d steps.", MaxChainSteps),
		}}
	}
	var problems []StepProblem
	for i := range steps {
		problems = append(problems, validateStep(i, &steps[i])...)
		problems = append(problems, onlyIfProblems(i, &steps[i])...)
	}
	return append(problems, testProblems(steps)...)
}

// onlyIfProblems names each condition of step i's only_if that a step cannot require, and an
// update_mods on a step other than a test.
func onlyIfProblems(i int, s *ChainStep) []StepProblem {
	var problems []StepProblem
	for _, name := range s.OnlyIf {
		if conditions[name].check == nil {
			problems = append(problems, StepProblem{
				fmt.Sprintf("steps[%d].only_if", i), ProblemInvalid,
				fmt.Sprintf("%q is not a condition a step can require.", name),
			})
		}
	}
	if s.UpdateMods && s.Type != StepTestUpdate {
		problems = append(problems, StepProblem{
			fmt.Sprintf("steps[%d].update_mods", i), ProblemInvalid, "Only a test of the update takes mod updates.",
		})
	}
	return problems
}

// testProblems checks how a chain's update test and update fit together: at most one of each,
// update_test_passed only after a test, and an update after a test only when the test passed.
func testProblems(steps []ChainStep) []StepProblem {
	var problems []StepProblem
	tested, updates := false, 0
	for i := range steps {
		s := &steps[i]
		requiresPass := slices.Contains(s.OnlyIf, ConditionUpdateTestPassed)
		switch {
		case s.Type == StepTestUpdate && tested:
			problems = append(problems, StepProblem{
				fmt.Sprintf("steps[%d].type", i), ProblemInvalid, "A chain tests the update at most once.",
			})
		case s.Type == StepTestUpdate && updates > 0:
			problems = append(problems, StepProblem{
				fmt.Sprintf("steps[%d].type", i), ProblemInvalid, "A test of the update comes before the update.",
			})
		case s.Type == StepGameUpdate && updates > 0:
			problems = append(problems, StepProblem{
				fmt.Sprintf("steps[%d].type", i), ProblemInvalid, "A chain updates the game at most once.",
			})
		case requiresPass && !tested:
			problems = append(problems, StepProblem{
				fmt.Sprintf("steps[%d].only_if", i), ProblemInvalid,
				"Only a step after a test of the update can require that it passed.",
			})
		case s.Type == StepGameUpdate && tested && !requiresPass:
			problems = append(problems, StepProblem{
				fmt.Sprintf("steps[%d].only_if", i), ProblemInvalid,
				"An update after a test of the update must require that the test passed.",
			})
		}
		if s.Type == StepTestUpdate {
			tested = true
		}
		if s.Type == StepGameUpdate {
			updates++
		}
	}
	return problems
}

func validateStep(i int, s *ChainStep) []StepProblem {
	field := func(name string) string { return fmt.Sprintf("steps[%d].%s", i, name) }
	switch s.Type {
	case StepBackup, StepStop, StepStart, StepRestart, StepGameUpdate, StepTestUpdate:
		return nil
	case StepWait:
		return secondsProblem(field("seconds"), s.Seconds)
	case StepWaitFor:
		var problems []StepProblem
		if conditions[s.Condition].wait == nil {
			problems = append(problems, StepProblem{
				field("condition"), ProblemInvalid, "Wait for ready or empty.",
			})
		}
		return append(problems, secondsProblem(field("seconds"), s.Seconds)...)
	case StepCommand:
		line, err := command.Validate(s.Command, command.ScopeAny)
		if err != nil {
			return []StepProblem{{field("command"), ProblemInvalid, "One line of at most 1,024 bytes."}}
		}
		s.Command = line
		return nil
	default:
		return []StepProblem{{field("type"), ProblemInvalid, "This is not a step a chain can run."}}
	}
}

// secondsProblem names the field when a wait of seconds is outside the allowed range.
func secondsProblem(field string, seconds int) []StepProblem {
	if seconds >= 1 && seconds <= MaxWaitSeconds {
		return nil
	}
	return []StepProblem{{field, ProblemOutOfRange, fmt.Sprintf("Between 1 and %d seconds.", MaxWaitSeconds)}}
}

// StopsServer reports whether any step takes a running server down.
func StopsServer(steps []ChainStep) bool {
	for i := range steps {
		switch steps[i].Type {
		case StepBackup, StepStop, StepRestart, StepGameUpdate:
			return true
		}
	}
	return false
}

func (s ChainStep) String() string {
	if len(s.OnlyIf) > 0 {
		bare := s
		bare.OnlyIf = nil
		return bare.String() + ", only if " + strings.Join(s.OnlyIf, " and ")
	}
	switch s.Type {
	case StepTestUpdate:
		if s.UpdateMods {
			return "test the update on a copy, with mod updates"
		}
		return "test the update on a copy"
	case StepCommand:
		return "send " + s.Command
	case StepWait:
		return fmt.Sprintf("wait %d seconds", s.Seconds)
	case StepWaitFor:
		if s.Condition == ConditionEmpty {
			return fmt.Sprintf("wait up to %d seconds for no players", s.Seconds)
		}
		return fmt.Sprintf("wait up to %d seconds for the server to be ready", s.Seconds)
	case StepJob:
		return s.Label
	default:
		return s.Type
	}
}

var (
	errWrongState    = errors.New("the server is not in a state this step can run from")
	errCommandFailed = errors.New("the command was not delivered")
	// errUnsavedStop is a stop step that requires a save whose server stopped without confirming one.
	errUnsavedStop = errors.New(
		"the server stopped without confirming it had written the world, so nothing after the stop ran",
	)
	// errStoppedElsewhere is a stop step that requires a save finding the server already stopped
	// by something other than the chain.
	errStoppedElsewhere = errors.New(
		"the server was stopped by something else while this began, so its world save could not be checked; run it again now that the server is stopped",
	)
	// ErrNoWorld is a backup of a stopped server whose save directory holds no files.
	ErrNoWorld = errors.New("the server has no world on disk, so there is nothing to back up")
)

// childJobError is a step's job ending without success.
type childJobError struct {
	kind, status, code, message string
}

func (e *childJobError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("the %s job %s", e.kind, e.status)
	}
	return fmt.Sprintf("the %s job %s: %s", e.kind, e.status, e.message)
}

const (
	defaultChainSettle  = 10 * time.Minute
	chainCommandTimeout = 30 * time.Second
)

// Chainer runs a list of steps against one instance in order, stopping at the first that
// fails. Each lifecycle step is submitted as the job it normally is and waited for.
type Chainer struct {
	DB          *store.DB
	Engine      *jobs.Engine
	Commands    commandSender
	Backupper   *Backupper
	Stopper     *Stopper
	Starter     *Starter
	Restarter   *Restarter
	GameUpdater *GameUpdater
	// Tester tests a scheduled game update on a copy before the chain applies it.
	Tester *UpdateTester
	// states wakes a step waiting for the instance to reach a state.
	states *stateWatch
	// Streams reads a server's log for the conditions a wait_for step waits on.
	Streams *instance.Streams
	// Settle is how long a backup step waits for the server it stopped to be started again.
	// Zero means ten minutes.
	Settle time.Duration
}

// ChainSubmission carries the inputs recorded when a chain job is queued.
type ChainSubmission struct {
	Instance *store.Instance
	Steps    []ChainStep
	// Kind is the job kind the chain runs as: KindChain, or the kind of a request such as a
	// world tool.
	Kind jobs.Kind
	// ScheduleID or RequestedBy says what triggered the chain; each step's job carries them.
	ScheduleID  string
	RequestedBy string
	Audit       *store.AuditEntry
	// Payload is what the job records.
	Payload any
	// From is the state the instance must be in when the chain begins. Empty accepts any.
	From instance.State
	// UnknownPlayers is how the empty condition treats a player count that is not known yet,
	// store.UnknownPlayersWait when empty. Set only by code that builds a chain itself.
	UnknownPlayers string
	// Space is what the chain reserves for all its steps, nil for none. A scheduled one is planned when it is
	// about to stop the server.
	Space *instance.SpaceReservation
}

// chainRun is what one run of a chain has learned, for the steps and conditions after it.
type chainRun struct {
	// test is the run's update test, nil until one runs.
	test *runTest
	// stoppedBefore is whether the server was stopped when the run began.
	stoppedBefore bool
	// stopSeen is set once the run reaches a stop step, run or skipped; a scheduled start after
	// one leaves a server that was stopped before the run stopped.
	stopSeen bool
	// after is what follows the step being run.
	after []ChainStep
	// gameUpdate is the result line of the run's game update, "" when it ran none.
	gameUpdate string
}

// note keeps what the finished job of a step says for the run's own result, nil for a step without one. It
// also logs it on jh, where it stays when a later step fails.
func (r *chainRun) note(jh *jobs.Handle, job *store.Job) {
	if job != nil && job.Kind == jobs.KindGameUpdate.String() {
		r.gameUpdate = deref(job.Message)
		jh.Log(r.gameUpdate)
	}
}

// Submit queues the chain. A person's game update step is refused for a modded server unless they
// confirmed it; a scheduled one is tested on a copy when it runs instead.
func (c *Chainer) Submit(ctx context.Context, in *ChainSubmission) (*store.Job, error) {
	for i := range in.Steps {
		if s := &in.Steps[i]; s.Type != StepGameUpdate || in.ScheduleID != "" {
			continue
		}
		if err := ConfirmModded(in.Instance, in.Steps[i].Confirmed); err != nil {
			return nil, err
		}
	}
	id := in.Instance.ID
	spec := &jobs.Spec{
		Kind: in.Kind, LockKey: jobs.ChainLockKey(id),
		InstanceID: &id, InstanceName: in.Instance.Name, ScheduleID: in.ScheduleID,
		RequestedBy: in.RequestedBy, Payload: in.Payload, Audit: in.Audit,
	}
	if in.Space != nil {
		spec.Space = in.Space
	}
	job, err := c.Engine.Submit(ctx, spec, c.Run(in))
	if err != nil {
		return nil, fmt.Errorf("submit chain for instance %s: %w", id, err)
	}
	return job, nil
}

// SubmitAfterPlayers submits step against the running inst. Given minutes, it warns the players
// first and waits up to that long for them to leave, all as one chain job; without, the step is
// its own job, as SubmitStep submits it. A restart or backup the server would not come back from is
// refused with a WorldTooNewError before any player is warned.
func (c *Chainer) SubmitAfterPlayers(
	ctx context.Context, inst *store.Instance, step *ChainStep, minutes int, origin StepOrigin,
) (*store.Job, error) {
	if minutes <= 0 {
		return c.SubmitStep(ctx, inst, step, origin)
	}
	if err := c.returnsFrom(ctx, inst, step.Type); err != nil {
		return nil, err
	}
	left := time.Duration(minutes) * time.Minute
	steps := []ChainStep{
		{Type: StepCommand, Command: "say " + PlayerWarning([]ChainStep{*step}, left)},
		{Type: StepWaitFor, Condition: ConditionEmpty, Seconds: minutes * 60},
		*step,
	}
	return c.Submit(ctx, &ChainSubmission{
		Instance: inst, Steps: steps, Kind: jobs.KindChain, From: instance.StateRunning,
		RequestedBy: origin.RequestedBy, Audit: origin.Audit, Payload: ChainPayload{Steps: steps},
	})
}

// returnsFrom returns a WorldTooNewError when a step of type typ would stop the running inst and could
// not start it again.
func (c *Chainer) returnsFrom(ctx context.Context, inst *store.Instance, typ string) error {
	switch typ {
	case StepRestart:
		return c.Starter.GameBuilds.CheckStart(ctx, inst)
	case StepBackup:
		return c.Starter.GameBuilds.CheckBackup(ctx, inst)
	}
	return nil
}

// ChainCancelPolicy lets a chain be cancelled at any point but the apply of a tested update: the
// step in flight finishes on its own and no further step runs.
func ChainCancelPolicy(checkpoint string) (cancellable bool, phase string) {
	return UpdateApplyCancelPolicy(checkpoint)
}

// chainMessage is a finished chain's result line: how many steps it skipped, and what its game update
// reported, "" for a chain without one.
func chainMessage(skipped, steps int, gameUpdate string) string {
	done := "All steps done"
	if skipped > 0 {
		done = fmt.Sprintf("Done, %d of %d steps skipped", skipped, steps)
	}
	switch {
	case gameUpdate == "":
		return done
	case skipped == 0:
		return gameUpdate
	default:
		return done + ". " + gameUpdate
	}
}

// Run is the chain job.
func (c *Chainer) Run(in *ChainSubmission) jobs.Runner {
	steps := in.Steps
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		if err := c.requireState(ctx, in.Instance.ID, in.From); err != nil {
			return jobs.Failed(errcode.InvalidState, err)
		}
		inst, err := c.fresh(ctx, in.Instance.ID)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		run := &chainRun{stoppedBefore: instance.State(inst.State) == instance.StateStopped}
		defer c.announceTest(ctx, run)
		defer func() { in.Space.Release() }()
		skipped := 0
		for i := range steps {
			step := &steps[i]
			if jh.CancelRequested(ctx) {
				return jobs.Outcome{Status: jobs.StatusCancelled}
			}
			jh.Progress(ctx, i*100/len(steps), fmt.Sprintf("step %d of %d: %s", i+1, len(steps), step))
			run.after = steps[i+1:]
			err := c.runChainStep(ctx, jh, in, run, step)
			switch {
			case err == nil:
				jh.Log(fmt.Sprintf("step %d done", i+1))
			case errors.Is(err, errStepSkipped):
				skipped++
				jh.Log(fmt.Sprintf("step %d %s", i+1, err))
			case errors.Is(err, jobs.ErrCancelRequested):
				return jobs.Outcome{Status: jobs.StatusCancelled}
			case ctx.Err() != nil, errors.Is(err, jobs.ErrShuttingDown):
				return jobs.Failed(errcode.Interrupted, fmt.Errorf("step %d (%s): %w", i+1, step, err))
			default:
				return jobs.Outcome{
					Status: jobs.StatusFailed, ErrorCode: chainFailureCode(err),
					Error: fmt.Sprintf("step %d of %d (%s) failed: %v", i+1, len(steps), step, err),
				}
			}
		}
		jh.Progress(ctx, 100, chainMessage(skipped, len(steps), run.gameUpdate))
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}
}

// requireState fails when the instance is not in want. An empty want accepts any state.
func (c *Chainer) requireState(ctx context.Context, instanceID string, want instance.State) error {
	if want == "" {
		return nil
	}
	inst, err := c.fresh(ctx, instanceID)
	if err != nil {
		return err
	}
	if state := instance.State(inst.State); state != want {
		return fmt.Errorf("%w: it is %s and this needs it %s", errWrongState, state, want)
	}
	return nil
}

// chainFailureCode names why a step failed in the registry's terms: the code of the job that
// failed when there is one.
func chainFailureCode(err error) string {
	var child *childJobError
	var conflict *store.JobConflict
	switch {
	case errors.As(err, &child) && child.code != "":
		return child.code
	case errors.As(err, &conflict):
		return errcode.JobInProgress.String()
	case errors.Is(err, store.ErrInstanceNameTaken):
		return errcode.NameTaken.String()
	case errors.Is(err, store.ErrBasePortTaken), errors.Is(err, instance.ErrPortsExhausted):
		return errcode.PortExhausted.String()
	case errors.Is(err, errWrongState), errors.Is(err, errStoppedElsewhere),
		errors.Is(err, store.ErrInstanceNotStopped):
		return errcode.InvalidState.String()
	case errors.Is(err, errCommandFailed):
		return errcode.Unavailable.String()
	case errors.Is(err, errUnsavedStop):
		return errcode.BackupUnverifiable.String()
	default:
		return failureCode(err).String()
	}
}
