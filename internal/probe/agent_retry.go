package probe

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"syscall"
	"time"
)

type modelRetryRecorder interface {
	ModelRetried(context.Context, int, string, int) error
}

func (a *Agent) streamModelStep(ctx context.Context, step int, request ModelRequest, emit func(Event)) (Message, error) {
	retries := min(max(a.config.ModelRetries, 0), 3)
	fallback := a.config.FallbackModel
	visible := false
	callback := func(event Event) {
		switch event.Type {
		case EventTextDelta, EventReasoningDelta, EventUsage:
			visible = true
		}
		emit(event)
	}
	for attempt := 0; ; attempt++ {
		message, err := streamProvider(ctx, a.provider, request, callback)
		if err == nil || ctx.Err() != nil || visible || message.Content != "" ||
			message.ReasoningContent != "" || len(message.ToolCalls) > 0 || !temporaryModelError(err) {
			return message, err
		}
		useFallback := attempt >= retries && fallback != "" && fallback != request.Model
		if attempt >= retries && !useFallback {
			return message, err
		}
		if useFallback {
			request.Model = fallback
			fallback = ""
		}
		delay := (150*time.Millisecond)<<attempt + time.Duration(rand.IntN(150))*time.Millisecond
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Message{}, ctx.Err()
		case <-timer.C:
		}
		if recorder, ok := a.config.Recorder.(modelRetryRecorder); ok {
			if err := recorder.ModelRetried(ctx, step, request.Model, attempt+1); err != nil {
				return Message{}, recordingError("model retry", err)
			}
		}
	}
}

func streamProvider(ctx context.Context, provider ModelProvider, request ModelRequest, emit func(Event)) (message Message, err error) {
	defer func() {
		if recover() != nil {
			err = &ModelError{Kind: "internal"}
		}
	}()
	return provider.Stream(ctx, request, emit)
}

func temporaryModelError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var model *ModelError
	if !errors.As(err, &model) {
		return false
	}
	switch model.Kind {
	case "http":
		return model.HTTPStatus == 429 || model.HTTPStatus >= 500 && model.HTTPStatus <= 599
	case "transport":
		var network net.Error
		return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
			(errors.As(err, &network) && network.Timeout())
	}
	return false
}
