package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"chat-agent/internal/channel"
	"chat-agent/internal/companion"
	"chat-agent/internal/interactive"
	"chat-agent/internal/media"
	"chat-agent/internal/turns"
)

type TurnSubmission struct {
	SessionID string
	RequestID string
	Content   string
	Mode      string
	Model     string
	Thinking  string
	Images    []media.Image
	Origin    turns.TurnOrigin
	// Supplement asks to fold this message into the turn that is already running
	// instead of queueing it as its own turn. Only the person sending can decide
	// that: the server cannot tell "only the first five pages" from "also check
	// the weather", and guessing wrong either loses a request or applies one the
	// user meant separately.
	Supplement bool
	inbox      *channel.Store
	regenerate *regeneration
}

type TurnSubmissionError struct {
	Status  int
	Message string
	Err     error
}

func (e *TurnSubmissionError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Message
}

func (e *TurnSubmissionError) Unwrap() error { return e.Err }

type TurnCompletion struct {
	SessionID   string
	RequestID   string
	RequestIDs  []string
	Text        string
	Origin      turns.TurnOrigin
	CompletedAt time.Time
}

// TurnCompletionObserver persists delivery intent only. It must not perform a
// network send from the model worker.
type TurnCompletionObserver interface {
	TurnCompleted(context.Context, TurnCompletion) error
}

func submissionError(status int, message string, err error) error {
	return &TurnSubmissionError{Status: status, Message: message, Err: err}
}

func turnSubmissionFailure(w http.ResponseWriter, err error) {
	var inputErr *TurnSubmissionError
	if errors.As(err, &inputErr) {
		fail(w, inputErr.Status, inputErr.Message)
		return
	}
	turnFailure(w, err)
}

// SubmitTurn is the single authenticated/authorized handoff into the existing
// turns queue. Callers remain responsible for authenticating their own channel.
func (s *Server) SubmitTurn(ctx context.Context, input TurnSubmission) (turns.Turn, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return turns.Turn{}, false, ctx.Err()
	default:
	}
	if input.Mode == "" {
		input.Mode = "auto"
	}
	if strings.HasPrefix(input.RequestID, regeneratePrefix) != (input.regenerate != nil) || !validID(input.SessionID) || !validID(input.RequestID) || strings.HasPrefix(input.RequestID, recoveryRequestPrefix) || (strings.TrimSpace(input.Content) == "" && len(input.Images) == 0) || len(input.Content) > 64<<10 || !companion.ValidMode(input.Mode) || len(input.Images) > 3 {
		return turns.Turn{}, false, submissionError(http.StatusBadRequest, "消息标识、内容或交流方式无效", nil)
	}
	sess, err := s.session(input.SessionID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return turns.Turn{}, false, submissionError(http.StatusNotFound, "会话不存在", err)
		}
		return turns.Turn{}, false, submissionError(http.StatusServiceUnavailable, "会话不可用，请检查数据目录或锁文件", err)
	}
	response, reserved, err := interactive.ParseResponse(input.Content)
	if err != nil || (reserved && (len(input.Images) > 0 || input.regenerate != nil)) {
		return turns.Turn{}, false, submissionError(http.StatusBadRequest, "互动答案格式无效，不能附带图片", err)
	}
	// A correction is folded into a turn that is already running, and that path
	// carries text only. Refusing is honest: accepting an attachment and dropping it
	// would silently change what the user said.
	if input.Supplement && (len(input.Images) > 0 || response != nil) {
		return turns.Turn{}, false, submissionError(http.StatusBadRequest, "补充当前任务目前只支持文字；图片和互动答案请单独发送", nil)
	}
	choice, err := s.selectChat(input.Model, input.Thinking)
	if err != nil {
		return turns.Turn{}, false, submissionError(http.StatusBadRequest, err.Error(), err)
	}
	if len(input.Images) > 0 && !choice.Vision {
		return turns.Turn{}, false, submissionError(http.StatusBadRequest, "所选模型不支持图片，请选择可看图的模型", nil)
	}
	// Legacy clients retry their original v1 identity. Explicit selectors or
	// images opt this submission into the versioned queue envelope.
	if input.Model != "" || input.Thinking != "" || len(input.Images) > 0 {
		input.Model, input.Thinking = choice.Model, choice.Thinking
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return turns.Turn{}, false, submissionError(http.StatusServiceUnavailable, "服务正在关闭", errors.New("server closing"))
	}
	if s.sessions[input.SessionID] != sess {
		return turns.Turn{}, false, submissionError(http.StatusConflict, "会话已经切换存储版本，请刷新后重试", nil)
	}
	if response != nil {
		if err := s.validateUIResponse(sess, input.SessionID, response); err != nil {
			return turns.Turn{}, false, submissionError(http.StatusConflict, err.Error(), err)
		}
	}
	disposition := "start"
	var active *runState
	if current := s.runs[input.SessionID]; current != nil {
		active = current
		// The runtime cannot safely inject into an in-flight provider request.
		// Messages inside the short admission window may join its batch; later
		// messages are durably queued for the next turn instead of pretending to
		// have steered the active model call.
		if current.queued {
			disposition = "merge_window"
		} else {
			disposition = "next_turn"
		}
	}
	queued, paused, err := s.turns.HasQueued(input.SessionID)
	if err != nil {
		return turns.Turn{}, false, err
	}
	if src := input.regenerate; src != nil {
		// Recheck after media resolution under the same lock as admission.
		messages := sess.Messages()
		if src.start < 0 || src.end > len(messages) || src.start >= src.end || messages[src.start].ID != src.anchor {
			return turns.Turn{}, false, submissionError(http.StatusConflict, errStaleQuestion.Error(), nil)
		}
		if active != nil || queued || paused || s.publicChannelSession(input.SessionID) {
			existing, e := s.turns.FindSubmission(input.SessionID, input.RequestID, input.Content, input.Mode, input.Model, input.Thinking, input.Images, input.Origin)
			if e == nil {
				return existing, true, nil
			}
			return turns.Turn{}, false, submissionError(http.StatusConflict, "当前任务尚未结束或会话不可重答", nil)
		}
	}
	// Existing IDs remain queryable even when all model slots are in use.
	if input.inbox == nil && s.runs[input.SessionID] == nil && !s.canStartLocked() && !paused {
		existing, err := s.turns.FindSubmission(input.SessionID, input.RequestID, input.Content, input.Mode, input.Model, input.Thinking, input.Images, input.Origin)
		if err == nil {
			existing.QueueDisposition = "duplicate"
			if existing.Status == "supplement" {
				existing.QueueDisposition = "current_task"
			}
			return existing, true, nil
		}
		if !errors.Is(err, turns.ErrNotFound) {
			return turns.Turn{}, false, err
		}
		return turns.Turn{}, false, submissionError(http.StatusTooManyRequests, "同时生成的会话过多，请稍后发送", nil)
	}
	turn, duplicate, err := s.turns.EnqueueWithOrigin(input.SessionID, input.RequestID, input.Content, input.Mode, input.Model, input.Thinking, input.Images, input.Origin)
	if err != nil {
		return turns.Turn{}, false, err
	}
	// Under the same admission lock as Begin: a running worker must not
	// consume a new channel request before its reply route is durable.
	if input.inbox != nil {
		if duplicate {
			if in, ok := input.inbox.InboxForRequest(input.SessionID, input.RequestID); ok && in.State != "accepted" {
				turn.QueueDisposition = "duplicate"
				return turn, true, nil
			}
		}
		if err := input.inbox.SetInboxState(input.RequestID, "queued", input.SessionID); err != nil {
			if !duplicate {
				_ = s.turns.Withdraw(input.SessionID, input.RequestID)
			}
			return turns.Turn{}, false, err
		}
		if !paused && active == nil && !s.canStartLocked() {
			if err := s.turns.WaitForCapacity(input.SessionID); err != nil {
				_ = s.turns.Pause(input.SessionID, true)
				return turns.Turn{}, false, err
			}
			s.waitForSlotLocked(input.SessionID)
			turn.QueueDisposition = "waiting_capacity"
			return turn, duplicate, nil
		}
	}
	// A supplement is an explicit request to join the running turn. It is only
	// honored when there is a live agent to receive it; otherwise the message stays
	// a normal queued turn rather than disappearing into a turn that already ended.
	if !duplicate && input.Supplement && active != nil && active.agent != nil {
		// The record is written before the runtime is told. That order is what makes
		// a retry idempotent and keeps the words after a restart; notifying first
		// would leave a crash window where the message exists nowhere.
		if accepted, markErr := s.turns.MarkSupplement(input.SessionID, turn.ID); markErr == nil {
			if active.agent.AddSupplement(turn.ID, input.Content) {
				accepted.QueueDisposition = "current_task"
				return accepted, false, nil
			}
			// The turn refused it after all. Put the request back rather than losing
			// it: it becomes an ordinary queued turn for the next round.
			if unmarkErr := s.turns.UnmarkSupplement(input.SessionID, turn.ID); unmarkErr != nil {
				log.Printf("supplement could not be returned to the queue: %v", unmarkErr)
				return turns.Turn{}, false, submissionError(http.StatusServiceUnavailable, "补充消息暂时无法受理，请稍后重试", unmarkErr)
			}
		}
	}
	if duplicate {
		// A retry of an already-accepted supplement reports the original outcome
		// instead of running the same words a second time.
		turn.QueueDisposition = "duplicate"
		if turn.Status == "supplement" {
			turn.QueueDisposition = "current_task"
		}
	} else {
		turn.QueueDisposition = disposition
	}
	if !duplicate && disposition == "merge_window" && active != nil && active.arrival != nil {
		select {
		case active.arrival <- struct{}{}:
		default:
		}
	}
	if !duplicate && !paused {
		s.startTurnWorkerLocked(input.SessionID, sess)
	}
	return turn, duplicate, nil
}
