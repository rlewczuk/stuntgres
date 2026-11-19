package pgsession

import (
	"errors"

	"stuntgres/internal/engine/session"
)

type parameterValue struct{ name, value string }

// ReportSettings reports changed settings at startup and ready boundaries.
func (s *Session) ReportSettings() error {
	values, err := s.settingsSnapshot()
	if err != nil {
		return err
	}
	return s.sendSettings(values)
}

func (s *Session) settingsSnapshot() ([]parameterValue, error) {
	var values []parameterValue
	for _, name := range []string{"server_version", "integer_datetimes", "application_name", "client_encoding", "server_encoding", "DateStyle", "IntervalStyle", "TimeZone", "standard_conforming_strings", "search_path", "default_transaction_read_only", "in_hot_standby", "scram_iterations"} {
		if value, ok := s.session.Setting(name); ok {
			values = append(values, parameterValue{name, value})
		}
	}
	name, superuser, retired, err := s.engine.ProtocolAuthorizationStatus(s.session)
	if err != nil {
		return nil, err
	}
	if !retired {
		privilege := "off"
		if superuser {
			privilege = "on"
		}
		values = append(values, parameterValue{"session_authorization", name}, parameterValue{"is_superuser", privilege})
	}
	return values, nil
}

// Startup and readyBoundary are the only report boundaries. Final current
// values coalesce intra-message changes and reflect rollback before reporting;
// Flush and individual extended commands must not publish transient settings.
func (s *Session) sendSettings(values []parameterValue) error {
	if s.lastSettings == nil {
		s.lastSettings = make(map[string]string, len(values))
	}
	for _, value := range values {
		if previous, exists := s.lastSettings[value.name]; exists && previous == value.value {
			continue
		}
		body, err := s.codec.appendText(s.ctx, nil, value.name)
		if err == nil {
			body, err = s.codec.appendText(s.ctx, body, value.value)
		}
		if err != nil {
			return err
		}
		if err := s.transport.Send('S', body); err != nil {
			return err
		}
		s.lastSettings[value.name] = value.value
	}
	return nil
}

func (s *Session) SendReady() error {
	if err := s.session.Check(s.ctx); err != nil {
		fatal := *Diagnostic(err)
		fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
		return &fatal
	}
	var state byte
	switch s.session.TransactionState() {
	case session.TxIdle:
		state = 'I'
	case session.TxActive, session.TxImplicit:
		state = 'T'
	case session.TxAborted:
		state = 'E'
	default:
		return errors.New("stuntgres: unfinished implicit transaction at ReadyForQuery")
	}
	return s.transport.Send('Z', []byte{state})
}

func (s *Session) readyBoundary() error {
	if s.ctx.Err() != nil {
		return nil
	}
	if s.observer != nil {
		s.observer.BeforeReady(s.ctx)
	}
	s.refreshEncoding()
	if _, err := s.DrainNotifications(); err != nil {
		return err
	}
	values, err := s.settingsSnapshot()
	if err != nil {
		return err
	}
	if err := s.sendSettings(values); err != nil {
		return err
	}
	if err := s.SendReady(); err != nil {
		return err
	}
	return s.transport.Flush()
}
func (s *Session) DrainNotifications() (<-chan struct{}, error) {
	if s.ctx.Err() != nil || s.session.TransactionState() != session.TxIdle {
		return nil, nil
	}
	for {
		event, available, wake, err := s.engine.PollProtocolNotification(s.session)
		if err != nil {
			return nil, err
		}
		if !available {
			return wake, nil
		}
		body := appendInt32(nil, uint32(event.PID))
		s.refreshEncoding()
		var conversionErr error
		body, conversionErr = s.codec.appendText(s.ctx, body, event.Channel)
		if conversionErr == nil {
			body, conversionErr = s.codec.appendText(s.ctx, body, event.Payload)
		}
		if conversionErr != nil {
			s.Fatal(conversionErr)
			fatal := *Diagnostic(conversionErr)
			fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
			return nil, &fatal
		}
		if err := s.transport.Send('A', body); err != nil {
			return nil, err
		}
		if err := s.transport.Flush(); err != nil {
			return nil, err
		}
	}
}
