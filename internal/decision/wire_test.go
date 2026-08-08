package decision

import (
	"context"
	"net"
	"testing"
	"time"

	magipb "magi/gen"
	"magi/internal/consensus"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestDecide_OverRealGRPC(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	NewServer(&fakeDecider{out: &consensus.Outcome{Status: "consensus", Answer: "42", Summary: "ok"}}).Register(gs)
	go gs.Serve(lis)
	defer gs.Stop()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := magipb.NewDecisionClient(conn).Decide(ctx, &magipb.DecideRequest{Scenario: "meaning of life?"})
	if err != nil {
		t.Fatalf("Decide over gRPC: %v", err)
	}
	if resp.Status != "consensus" || resp.Answer != "42" {
		t.Errorf("resp = %+v, want mapped outcome over the wire", resp)
	}
}
