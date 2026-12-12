// Package services serves the SystemService RPCs: the About page and the
// update check.
package services

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/api/panmail/v1/panmailv1connect"
	"github.com/gsoultan/panmail/internal/auth/middlewares"
	"github.com/gsoultan/panmail/internal/update"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// What the About page says about Panmail.
const (
	Description = "Panmail is a high-performance, self-hosted messaging gateway. It sits between your " +
		"applications and the services that deliver their messages (mail servers and email " +
		"providers, Firebase Cloud Messaging for push) and gives them one API for sending, with " +
		"templates, automatic retries and failover, suppression lists, inbound mail, webhooks " +
		"and delivery analytics on every channel, across multiple tenants."
	Copyright = "Copyright © 2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>"
	License   = "MIT License"
	Homepage  = "https://github.com/" + update.DefaultRepository
)

type systemService struct {
	checker *update.Checker
}

// New returns the SystemService handler.
func New(checker *update.Checker) panmailv1connect.SystemServiceHandler {
	return &systemService{checker: checker}
}

func (s *systemService) GetAbout(context.Context, *connect.Request[panmailv1.GetAboutRequest]) (*connect.Response[panmailv1.GetAboutResponse], error) {
	return connect.NewResponse(&panmailv1.GetAboutResponse{About: &panmailv1.About{
		Version:       s.checker.Current,
		Description:   Description,
		Copyright:     Copyright,
		License:       License,
		Homepage:      Homepage,
		InstallMethod: methodToProto(s.checker.Method),
	}}), nil
}

func (s *systemService) CheckForUpdate(ctx context.Context, req *connect.Request[panmailv1.CheckForUpdateRequest]) (*connect.Response[panmailv1.CheckForUpdateResponse], error) {
	r, err := s.checker.Check(ctx, req.Msg.GetForce())
	if err != nil && !errors.Is(err, update.ErrChecksDisabled) {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&panmailv1.CheckForUpdateResponse{Update: s.info(ctx, r)}), nil
}

func (s *systemService) ApplyUpdate(ctx context.Context, req *connect.Request[panmailv1.ApplyUpdateRequest]) (*connect.Response[panmailv1.ApplyUpdateResponse], error) {
	by, _ := middlewares.GetUserID(ctx)
	if by == "" {
		by = "(api key)"
	}
	if err := s.checker.Request(ctx, req.Msg.GetVersion(), by, false); err != nil {
		code := connect.CodeFailedPrecondition
		if errors.Is(err, update.ErrUpdateRunning) {
			code = connect.CodeAborted
		}
		return nil, connect.NewError(code, err)
	}
	return connect.NewResponse(&panmailv1.ApplyUpdateResponse{Update: s.info(ctx, s.checker.Last())}), nil
}

func (s *systemService) info(ctx context.Context, r update.Result) *panmailv1.UpdateInfo {
	info := &panmailv1.UpdateInfo{
		CurrentVersion:  s.checker.Current,
		UpdateAvailable: r.Available,
		CheckError:      r.Err,
		ChecksEnabled:   s.checker.Enabled,
		InstallMethod:   methodToProto(s.checker.Method),
	}
	if !r.CheckedAt.IsZero() {
		info.CheckedAt = timestamppb.New(r.CheckedAt)
	}
	if rel := r.Latest; rel != nil {
		info.LatestVersion = rel.Version.String()
		info.ReleaseName = rel.Name
		info.ReleaseUrl = rel.URL
		info.ReleaseNotes = rel.Notes
		if !rel.PublishedAt.IsZero() {
			info.PublishedAt = timestamppb.New(rel.PublishedAt)
		}
		info.UpgradeCommand = update.UpgradeCommand(s.checker.Method, rel.Version)
	}
	info.CanApply, info.CannotApplyReason = s.checker.Applicability(ctx)
	if info.CanApply && !r.Available {
		// Nothing to apply is not a reason worth showing; the button is
		// simply absent.
		info.CanApply = false
	}

	st := s.checker.Status()
	info.Progress = &panmailv1.UpdateProgress{
		State:       stateToProto(st.State),
		FromVersion: st.FromVersion,
		ToVersion:   st.ToVersion,
		Message:     st.Message,
		RequestedBy: st.RequestedBy,
	}
	if !st.UpdatedAt.IsZero() {
		info.Progress.UpdatedAt = timestamppb.New(st.UpdatedAt)
	}
	return info
}

func methodToProto(m update.Method) panmailv1.InstallMethod {
	switch m {
	case update.MethodDeb:
		return panmailv1.InstallMethod_INSTALL_METHOD_DEB
	case update.MethodRPM:
		return panmailv1.InstallMethod_INSTALL_METHOD_RPM
	case update.MethodContainer:
		return panmailv1.InstallMethod_INSTALL_METHOD_DOCKER
	case update.MethodKubernetes:
		return panmailv1.InstallMethod_INSTALL_METHOD_KUBERNETES
	case update.MethodBinary:
		return panmailv1.InstallMethod_INSTALL_METHOD_BINARY
	}
	return panmailv1.InstallMethod_INSTALL_METHOD_UNSPECIFIED
}

func stateToProto(s update.State) panmailv1.UpdateState {
	switch s {
	case update.StateRequested:
		return panmailv1.UpdateState_UPDATE_STATE_REQUESTED
	case update.StateDownloading:
		return panmailv1.UpdateState_UPDATE_STATE_DOWNLOADING
	case update.StateInstalling:
		return panmailv1.UpdateState_UPDATE_STATE_INSTALLING
	case update.StateRestarting:
		return panmailv1.UpdateState_UPDATE_STATE_RESTARTING
	case update.StateSucceeded:
		return panmailv1.UpdateState_UPDATE_STATE_SUCCEEDED
	case update.StateFailed:
		return panmailv1.UpdateState_UPDATE_STATE_FAILED
	case update.StateRolledBack:
		return panmailv1.UpdateState_UPDATE_STATE_ROLLED_BACK
	}
	return panmailv1.UpdateState_UPDATE_STATE_IDLE
}
