package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	raft "github.com/kitsunium/sdk/pkg/v1/app/consensus"
)

// Counting bytes distinguishes a single application from a duplicate replay.
type machine struct{ sum atomic.Int64 }

func (m *machine) Apply(e raft.EntryValue) any { return m.sum.Add(int64(len(e.Data))) }

type image int64

func (i image) WriteTo(w io.Writer) (int64, error) {
	n, err := fmt.Fprint(w, int64(i))
	return int64(n), err
}
func (image) Release()                              {}
func (m *machine) Snapshot() (raft.Snapshot, error) { return image(m.sum.Load()), nil }
func (m *machine) Restore(r io.Reader, _ raft.SnapshotMetaValue) error {
	var sum int64
	if _, err := fmt.Fscan(r, &sum); err != nil {
		return err
	}
	m.sum.Store(sum)
	return nil
}

// These three volatile nodes measure the source facade, separately from
// qualification on three independently failing hosts in F27.
func exercise(ctx context.Context) (err error) {
	net := raft.NewMemoryNetwork()
	id := raft.ClusterID{42}
	var members []raft.MemberValue
	var configs []raft.Config
	var replicas [3]machine
	for i := range replicas {
		log := raft.NewMemoryLog()
		slot := fmt.Sprintf("member%d", i)
		node, inc, e := raft.InitLog(log, id, slot)
		if e != nil {
			return e
		}
		members = append(members, raft.MemberValue{ID: node, Incarnation: inc, Slot: slot, SPKI: raft.MemorySPKI(node), Voter: true})
		configs = append(configs, raft.Config{
			Cluster: id, Machine: &replicas[i], Log: log, Snapshots: raft.NewMemorySnapshots(),
			Transport: raft.NewMemoryTransport(net, node), Durability: raft.DurabilityVolatile,
			InitialTiming: raft.TimingContractSpec{HeartbeatInterval: 10 * time.Millisecond, ElectionTimeoutMin: 100 * time.Millisecond, ElectionTimeoutMax: 200 * time.Millisecond},
			MaxLogBytes:   1 << 30, MaxSnapshotBytes: 1 << 30, MinVoters: 3,
		})
	}
	var nodes []*raft.Node
	for i := range configs {
		if err = raft.Bootstrap(ctx, &configs[i], members); err != nil {
			return err
		}
		node, e := raft.NewNode(configs[i])
		if e != nil {
			return e
		}
		nodes = append(nodes, node)
		defer func() {
			stop, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err = errors.Join(err, node.Close(stop))
		}()
	}
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		for i, node := range nodes {
			if node.Status().Leader != members[i].ID {
				continue
			}
			token, n, e := raft.ProposeAs[int64](ctx, node, []byte("abc"))
			if errors.Is(e, raft.NotLeader) {
				continue
			}
			if e != nil {
				return e
			}
			if n != 3 {
				return errors.New("wrong proposal result")
			}
			for j, peer := range nodes {
				if err = peer.WaitApplied(ctx, token); err != nil {
					return err
				}
				if replicas[j].sum.Load() != 3 {
					return errors.New("replica diverged")
				}
			}
			return nil
		}
	}
}
