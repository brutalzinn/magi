// Package decision serves Magi's public Decision gRPC contract. It wraps a full
// Protocol 111 deliberation behind one request/response so any client — such as a
// Tesseract plugin — can consult the Magi over gRPC. Magi is its own application;
// this is the seam it exposes, not a plugin implementation.
package decision

import (
	"context"
	"fmt"

	magipb "magi/gen"
	"magi/internal/consensus"

	"google.golang.org/grpc"
)

// Decider runs one deliberation over a scenario. *consensus.Orchestrator satisfies it.
type Decider interface {
	Run(ctx context.Context, scenario string) (*consensus.Outcome, error)
}

// Server implements magipb.DecisionServer over a Decider.
type Server struct {
	magipb.UnimplementedDecisionServer
	decide Decider
}

// NewServer exposes a Decider as the Decision service.
func NewServer(d Decider) *Server { return &Server{decide: d} }

// Register attaches the Decision service to a gRPC server.
func (s *Server) Register(gs *grpc.Server) {
	magipb.RegisterDecisionServer(gs, s)
}

func (s *Server) Decide(ctx context.Context, req *magipb.DecideRequest) (*magipb.DecideResponse, error) {
	if req.Scenario == "" {
		return nil, fmt.Errorf("scenario is required")
	}
	out, err := s.decide.Run(ctx, req.Scenario)
	if err != nil {
		return nil, fmt.Errorf("deliberation failed: %w", err)
	}
	return &magipb.DecideResponse{
		Status:   out.Status,
		Answer:   out.Answer,
		Summary:  out.Summary,
		Executed: out.Executed,
		Rounds:   int32(out.Rounds),
		Action:   out.Action.GetToolName(),
	}, nil
}
