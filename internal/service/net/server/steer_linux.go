//go:build linux

package server

import (
	"cmp"
	"crypto/rand"
	"encoding/binary"
	stdnet "net"
	"runtime"
	"syscall"
	"unsafe"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

const (
	// soAttachReuseportCBPF is SO_ATTACH_REUSEPORT_CBPF
	// (include/uapi/asm-generic/socket.h, Linux 4.5): a classic BPF program that
	// picks the socket of a SO_REUSEPORT group by its return value.
	soAttachReuseportCBPF int = 51
	// soDetachReuseportBPF is SO_DETACH_REUSEPORT_BPF (Linux 5.3): it removes
	// the program of the socket's reuseport group, whichever member attached it.
	soDetachReuseportBPF int = 68
	// skfAdOff is SKF_AD_OFF (include/uapi/linux/filter.h): an absolute load past
	// it reads a socket-filter extension.
	skfAdOff int32 = -0x1000
	// skfAdCPU is SKF_AD_CPU, the extension of the CPU the softirq runs on.
	skfAdCPU int32 = 36
	// bpfLdWAbs is BPF_LD|BPF_W|BPF_ABS (include/uapi/linux/bpf_common.h).
	bpfLdWAbs uint16 = 0x20
	// bpfAluModK is BPF_ALU|BPF_MOD|BPF_K.
	bpfAluModK uint16 = 0x94
	// bpfRetA is BPF_RET|BPF_A.
	bpfRetA uint16 = 0x16
	// skfAdProtocol is SKF_AD_PROTOCOL, the extension of skb->protocol in host
	// order: 0x0800 for IPv4, 0x86DD for IPv6.
	skfAdProtocol int32 = 0
	// skfNetOff is SKF_NET_OFF: an absolute or indirect load past it reads from
	// the network header. In a reuseport program the skb's data already starts
	// past the UDP header (run_bpf_filter pulls it, net/core/sock_reuseport.c),
	// so the source address and port are read relative to the network header.
	skfNetOff int32 = -0x100000
	// ethPIPv6 is ETH_P_IPV6, SKF_AD_PROTOCOL's answer for an IPv6 datagram.
	ethPIPv6 uint32 = 0x86DD
	// bpfLdHAbs is BPF_LD|BPF_H|BPF_ABS.
	bpfLdHAbs uint16 = 0x28
	// bpfLdHInd is BPF_LD|BPF_H|BPF_IND: A = 16 bits at X + k.
	bpfLdHInd uint16 = 0x48
	// bpfLdxMSH is BPF_LDX|BPF_B|BPF_MSH: X = 4 * (the byte at k & 0xf), the
	// IPv4 header's length.
	bpfLdxMSH uint16 = 0xb1
	// bpfLdMem is BPF_LD|BPF_MEM: A = M[k].
	bpfLdMem uint16 = 0x60
	// bpfSt is BPF_ST: M[k] = A.
	bpfSt uint16 = 0x02
	// bpfTax is BPF_MISC|BPF_TAX: X = A.
	bpfTax uint16 = 0x07
	// bpfAluMulK is BPF_ALU|BPF_MUL|BPF_K.
	bpfAluMulK uint16 = 0x24
	// bpfAluXorX is BPF_ALU|BPF_XOR|BPF_X.
	bpfAluXorX uint16 = 0xac
	// bpfAluRshK is BPF_ALU|BPF_RSH|BPF_K.
	bpfAluRshK uint16 = 0x74
	// bpfJeqK is BPF_JMP|BPF_JEQ|BPF_K.
	bpfJeqK uint16 = 0x15
	// bpfJa is BPF_JMP|BPF_JA: an unconditional jump of k instructions.
	bpfJa uint16 = 0x05
	// mixShiftHigh is murmur3's first finaliser shift: it folds the hash's high
	// bits onto the low ones that mod n reads.
	mixShiftHigh uint32 = 16
	// mixShiftLow is murmur3's second finaliser shift, after the multiply.
	mixShiftLow uint32 = 13
)

// boundHashAttaches says the platform has a reuseport program to bound a
// sharded group with (#1629): Linux's SO_ATTACH_REUSEPORT_CBPF.
const boundHashAttaches bool = true

// sockFilter is struct sock_filter (include/uapi/linux/filter.h).
type sockFilter struct {
	// code, jt and jf are the opcode and its jump offsets.
	code   uint16
	jt, jf uint8
	// k is the operand.
	k uint32
}

// sockFprog is struct sock_fprog: the length, then the instructions.
type sockFprog struct {
	// length is the program's instruction count.
	length uint16
	// filter is the program.
	filter *sockFilter
}

// attachSteer installs the program that hands each datagram to the socket of
// index cpu mod n of the group's sockets, on the first of them: the kernel keeps
// one program per reuseport group, whichever socket carries it. EINVAL or EPERM,
// a seccomp filter or a kernel before 4.5, leave the hash spread (#977).
func attachSteer(sockets []stdnet.PacketConn) error {
	//: one socket spreads over nothing, and a program modulo one answers zero.
	if len(sockets) <= 1 {
		//: nothing to attach.
		return nil
	}
	//: the CPU's program, which answers an index among the shards too.
	return attachProgram(sockets, cpuModProgram(uint32(len(sockets))))
}

// attachBound installs the program that hands each datagram to the shard its
// source's keyed hash names, on the first of the group's sockets (#1629): the
// kernel places a socket that joins the port after the shards at an index past
// theirs, and the program never answers one, so that socket is never chosen.
// The keys are drawn for each attach, so nobody outside picks a shard by
// choosing its source ports. EINVAL or EPERM leave the kernel's hash.
func attachBound(sockets []stdnet.PacketConn) error {
	//: one socket shares its port with no shard of its own.
	if len(sockets) <= 1 {
		//: nothing to attach.
		return nil
	}
	//: crypto/rand.Read never fails (Go 1.24): it crashes the program rather
	//: than answer predictable bytes.
	var keys [12]byte
	_, _ = rand.Read(keys[:])
	program := boundHashProgram(uint32(len(sockets)),
		binary.LittleEndian.Uint32(keys[0:]), binary.LittleEndian.Uint32(keys[4:]), binary.LittleEndian.Uint32(keys[8:]))
	//: the keyed hash's program.
	return attachProgram(sockets, program)
}

// attachProgram attaches program to the reuseport group of sockets, through the
// first: the kernel keeps one program per group, whichever socket carries it,
// and the last attached replaces the one before.
func attachProgram(sockets []stdnet.PacketConn, program []sockFilter) error {
	raw, err := packetSocket(sockets[0]).SyscallConn()
	//: without the descriptor there is nothing to attach to.
	if err != nil {
		//: the row's reason.
		return err
	}
	var attachErr error
	cerr := raw.Control(func(fd uintptr) {
		attachErr = steerAttach(int(fd), program)
	})
	//: the socket's failure first, then the kernel's answer, nil once attached.
	return cmp.Or(cerr, attachErr)
}

// steerAttach is the setsockopt attachSteer makes; a test swaps it to answer what
// a seccomp filter would.
var steerAttach func(fd int, program []sockFilter) error = func(fd int, program []sockFilter) error {
	//: the kernel reads the program through the pointer inside sock_fprog, so
	//: the instructions must stay where they are for the call.
	var pin runtime.Pinner
	pin.Pin(&program[0])
	defer pin.Unpin()
	prog := sockFprog{length: uint16(len(program)), filter: &program[0]}
	//: SetsockoptString is what every linux arch's setsockopt goes through
	//: (socketcall on 386), and copies the bytes of sock_fprog; its pointer
	//: inside them is the one pinned above.
	bytesOf := unsafe.String((*byte)(unsafe.Pointer(&prog)), unsafe.Sizeof(prog))
	if err := syscall.SetsockoptString(fd, syscall.SOL_SOCKET, soAttachReuseportCBPF, bytesOf); err != nil {
		//: the kernel's refusal, named on the row.
		return errs.Wrap(corenet.ListenFailed, errs.WrapParams{}, errs.String("cause", "setsockopt SO_ATTACH_REUSEPORT_CBPF: "+err.Error()))
	}
	//: attached.
	return nil
}

// detachProgram removes the reuseport program of pc's group (#1629). The
// program belongs to the kernel's group, which lives while any socket stays in
// it: left behind, it would keep answering an index among the closed shards to
// the sockets that joined the port, a successor's included. ENOENT, no program
// on the group, and ENOPROTOOPT or EINVAL, a kernel before 5.3 that cannot
// detach one, are no failure here: there is nothing more to do.
func detachProgram(pc stdnet.PacketConn) {
	raw, err := packetSocket(pc).SyscallConn()
	//: a socket already gone has no group to leave a program in.
	if err != nil {
		return
	}
	//: the kernel reads an int it ignores; whatever it answers, the shards
	//: close next.
	swallowErr(raw.Control(func(fd uintptr) {
		swallowErr(syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soDetachReuseportBPF, 0))
	}))
}

// cpuModProgram is the steering program: A = cpu; A %= n; return A.
func cpuModProgram(n uint32) []sockFilter {
	offset := skfAdOff + skfAdCPU
	//: three instructions.
	return []sockFilter{
		{code: bpfLdWAbs, k: uint32(offset)},
		{code: bpfAluModK, k: n},
		{code: bpfRetA},
	}
}

// boundHashProgram is the bounding program of a group of n shards: a hash of
// the datagram's source address and port, keyed by k1, k2 and k3, modulo n.
// A flow, one source address and port, stays on one shard; the answer is below
// n, never the index of a socket that joined the port after the shards.
//
// IPv4 reads the source address at the network header's offset 12 and the
// source port past the header's length (its IHL); IPv6 mixes the source
// address's four words at offsets 8 to 20 and reads the port at 40, the fixed
// header's end — a datagram carrying an extension header has its port read
// from the extension instead, still the same bytes for every datagram of its
// flow, so still one shard per flow. A dual-stack socket's IPv4 datagram
// reads 0x0800 and takes the IPv4 branch. The finaliser follows murmur3's —
// fold the high half, multiply by k3, fold again — so mod n reads bits every
// input bit reached. A load the packet cannot satisfy ends a classic BPF
// program with 0 (bpf_convert_filter's LD_ABS and LD_IND), an index below n
// too. It does not read SKF_AD_RXHASH: that is skb->hash as the driver left
// it, 0 on a card without RSS and with RPS off, which would send every
// datagram to shard 0.
func boundHashProgram(n, k1, k2, k3 uint32) []sockFilter {
	k1, k2, k3 = k1|1, k2|1, k3|1
	ipv4Branch := []sockFilter{
		{code: bpfLdWAbs, k: netAt(12)},
		{code: bpfAluMulK, k: k1},
		{code: bpfSt},
		{code: bpfLdxMSH, k: netAt(0)},
		{code: bpfLdHInd, k: netAt(0)},
		{code: bpfAluMulK, k: k2},
		{code: bpfTax},
		{code: bpfLdMem},
		{code: bpfAluXorX},
	}
	ipv6Branch := []sockFilter{
		{code: bpfLdWAbs, k: netAt(8)},
		{code: bpfAluMulK, k: k1},
		{code: bpfTax},
		{code: bpfLdWAbs, k: netAt(12)},
		{code: bpfAluXorX},
		{code: bpfAluMulK, k: k1},
		{code: bpfTax},
		{code: bpfLdWAbs, k: netAt(16)},
		{code: bpfAluXorX},
		{code: bpfAluMulK, k: k1},
		{code: bpfTax},
		{code: bpfLdWAbs, k: netAt(20)},
		{code: bpfAluXorX},
		{code: bpfAluMulK, k: k1},
		{code: bpfSt},
		{code: bpfLdHAbs, k: netAt(40)},
		{code: bpfAluMulK, k: k2},
		{code: bpfTax},
		{code: bpfLdMem},
		{code: bpfAluXorX},
	}
	tail := []sockFilter{
		{code: bpfSt},
		{code: bpfAluRshK, k: mixShiftHigh},
		{code: bpfTax},
		{code: bpfLdMem},
		{code: bpfAluXorX},
		{code: bpfAluMulK, k: k3},
		{code: bpfSt},
		{code: bpfAluRshK, k: mixShiftLow},
		{code: bpfTax},
		{code: bpfLdMem},
		{code: bpfAluXorX},
		{code: bpfAluModK, k: n},
		{code: bpfRetA},
	}
	program := make([]sockFilter, 0, 2+len(ipv6Branch)+1+len(ipv4Branch)+len(tail))
	program = append(program,
		sockFilter{code: bpfLdWAbs, k: extensionAt(skfAdProtocol)},
		//: IPv6 falls through to its branch; anything else takes IPv4's: a UDP
		//: socket is handed no third family, and whatever it reads answers below n.
		sockFilter{code: bpfJeqK, jt: 0, jf: uint8(len(ipv6Branch) + 1), k: ethPIPv6},
	)
	program = append(program, ipv6Branch...)
	//: past IPv4's branch, to the shared finaliser.
	program = append(program, sockFilter{code: bpfJa, k: uint32(len(ipv4Branch))})
	program = append(program, ipv4Branch...)
	//: the finaliser, then the shard.
	return append(program, tail...)
}

// netAt is the operand of a load of the byte at off past the network header,
// two's complement as the kernel reads it.
func netAt(off int32) uint32 {
	//: SKF_NET_OFF + off, a negative int32 the instruction carries unsigned.
	return uint32(skfNetOff + off)
}

// extensionAt is the operand of a load of the socket-filter extension ext.
func extensionAt(ext int32) uint32 {
	//: SKF_AD_OFF + ext, a negative int32 the instruction carries unsigned.
	return uint32(skfAdOff + ext)
}
