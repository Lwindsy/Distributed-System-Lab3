package chord

import (
    "crypto/sha1"
    "encoding/hex"
    "fmt"
    "log"
    "math/big"
    "net"
    "net/rpc"
    "sync"
    "time"
)

type Key string
type NodeAddress string // "ip:port"

const (
    KeySize   = sha1.Size * 8 // 160 bits
    maxSteps  = 32            // max hops in iterative lookup
    printHash = 8             // how many hex chars to show when printing IDs
)

var (
    two     = big.NewInt(2)
    hashMod = new(big.Int).Exp(two, big.NewInt(KeySize), nil)
)

// ---------- FileStore 抽象（basic 用内存，advanced 可换实现） ----------

type FileStore interface {
    Put(key Key, data []byte) error
    Get(key Key) ([]byte, bool, error)
    List() []Key
}

type InMemoryStore struct {
    mu   sync.RWMutex
    data map[Key][]byte
}

func NewInMemoryStore() *InMemoryStore {
    return &InMemoryStore{data: make(map[Key][]byte)}
}

func (s *InMemoryStore) Put(key Key, data []byte) error {
    s.mu.Lock()
    defer s.mu.Unlock()
    s.data[key] = data
    return nil
}

func (s *InMemoryStore) Get(key Key) ([]byte, bool, error) {
    s.mu.RLock()
    defer s.mu.RUnlock()
    v, ok := s.data[key]
    if !ok {
        return nil, false, nil
    }
    return v, true, nil
}

func (s *InMemoryStore) List() []Key {
    s.mu.RLock()
    defer s.mu.RUnlock()
    out := make([]Key, 0, len(s.data))
    for k := range s.data {
        out = append(out, k)
    }
    return out
}

// ---------- hash & ring 工具 ----------

func hashString(s string) *big.Int {
    h := sha1.New()
    h.Write([]byte(s))
    return new(big.Int).SetBytes(h.Sum(nil))
}

func HashAddress(addr NodeAddress) *big.Int {
    return hashString(string(addr))
}

// between: elt ∈ (start,end] (inclusive=true) 或 (start,end) (inclusive=false)
func between(start, elt, end *big.Int, inclusive bool) bool {
    if end.Cmp(start) > 0 {
        if inclusive {
            return start.Cmp(elt) < 0 && elt.Cmp(end) <= 0
        }
        return start.Cmp(elt) < 0 && elt.Cmp(end) < 0
    } else if end.Cmp(start) < 0 {
        if inclusive {
            return start.Cmp(elt) < 0 || elt.Cmp(end) <= 0
        }
        return start.Cmp(elt) < 0 || elt.Cmp(end) < 0
    }
    // start == end: 全环
    if inclusive {
        return true
    }
    return elt.Cmp(start) != 0
}

func FormatID(id *big.Int) string {
    hexStr := fmt.Sprintf("%040x", id)
    if len(hexStr) > printHash {
        hexStr = hexStr[:printHash]
    }
    return hexStr
}

// ---------- RPC types ----------

type FindSuccessorArgs struct {
    ID *big.Int
}

type FindSuccessorReply struct {
    Found bool
    Node  NodeAddress
}

type GetPredecessorArgs struct{}

type GetPredecessorReply struct {
    Predecessor NodeAddress
}

type NotifyArgs struct {
    Node NodeAddress
}

type NotifyReply struct{}

type GetSuccessorsArgs struct{}

type GetSuccessorsReply struct {
    Successors []NodeAddress
}

type PingArgs struct{}

type PingReply struct{}

type StoreFileArgs struct {
    Name    string
    Content []byte
}

type StoreFileReply struct{}

type LookupFileArgs struct {
    Name string
}

type LookupFileReply struct {
    Found   bool
    Content []byte
}

// ---------- Node ----------

type Node struct {
    mu sync.Mutex

    Address NodeAddress
    ID      *big.Int
    M       int

    Finger      []NodeAddress // indices 1..M
    Predecessor NodeAddress
    Successors  []NodeAddress // length = r
    nextFinger  int

    Store FileStore
}

// NewNode: 创建节点（先当成单节点 ring，之后 join 会改 successor）
func NewNode(bindAddr string, r int, idHex string, store FileStore) (*Node, error) {
    if r < 1 || r > 32 {
        return nil, fmt.Errorf("r must be in [1,32]")
    }
    if store == nil {
        store = NewInMemoryStore()
    }

    addr := NodeAddress(bindAddr)
    n := &Node{
        Address:    addr,
        M:          KeySize,
        Finger:     make([]NodeAddress, KeySize+1),
        Successors: make([]NodeAddress, r),
        Store:      store,
    }

    // 计算 ID
    if idHex != "" {
        if len(idHex) != 40 {
            return nil, fmt.Errorf("idHex must be 40 hex chars (SHA1)")
        }
        b, err := hex.DecodeString(idHex)
        if err != nil || len(b) != sha1.Size {
            return nil, fmt.Errorf("invalid idHex: %v", err)
        }
        n.ID = new(big.Int).SetBytes(b)
    } else {
        n.ID = hashString(bindAddr)
    }

    n.create()
    return n, nil
}

// StartRPCServer: 注册 RPC 并监听
func (n *Node) StartRPCServer() (net.Listener, error) {
    if err := rpc.Register(n); err != nil {
        return nil, fmt.Errorf("rpc.Register: %w", err)
    }
    l, err := net.Listen("tcp", string(n.Address))
    if err != nil {
        return nil, fmt.Errorf("listen: %w", err)
    }
    go func() {
        for {
            conn, err := l.Accept()
            if err != nil {
                continue
            }
            go rpc.ServeConn(conn)
        }
    }()
    return l, nil
}

// StartBackground: 周期性跑 stabilize / fix_fingers / check_predecessor
func (n *Node) StartBackground(tsMs, tffMs, tcpMs int) {
    stabTicker := time.NewTicker(time.Duration(tsMs) * time.Millisecond)
    fingerTicker := time.NewTicker(time.Duration(tffMs) * time.Millisecond)
    predTicker := time.NewTicker(time.Duration(tcpMs) * time.Millisecond)

    go func() {
        defer stabTicker.Stop()
        defer fingerTicker.Stop()
        defer predTicker.Stop()

        for {
            select {
            case <-stabTicker.C:
                n.stabilize()
            case <-fingerTicker.C:
                n.fixFingers()
            case <-predTicker.C:
                n.checkPredecessor()
            }
        }
    }()
}

// Join: 通过已知节点地址加入 ring
func (n *Node) Join(existing string) error {
    n.mu.Lock()
    n.Predecessor = ""
    n.mu.Unlock()

    succ, err := findSuccessorIterative(NodeAddress(existing), n.ID)
    if err != nil {
        return err
    }

    n.mu.Lock()
    n.Successors[0] = succ
    n.mu.Unlock()
    return nil
}

// ResponsibleFor: 是否是 key 的主负责节点 (predecessor, self]
func (n *Node) ResponsibleFor(id *big.Int) bool {
    n.mu.Lock()
    defer n.mu.Unlock()

    if n.Predecessor == "" || n.Predecessor == n.Address {
        return true
    }
    predID := HashAddress(n.Predecessor)
    return between(predID, id, n.ID, true)
}

// ---------- RPC methods ----------

// FindSuccessor: 迭代式 lookup 的单步
func (n *Node) FindSuccessor(args *FindSuccessorArgs, reply *FindSuccessorReply) error {
    n.mu.Lock()
    defer n.mu.Unlock()

    succ := n.getSuccessorLocked()
    if succ == "" {
        reply.Found = true
        reply.Node = n.Address
        return nil
    }

    nID := n.ID
    succID := HashAddress(succ)

    if between(nID, args.ID, succID, true) {
        reply.Found = true
        reply.Node = succ
        return nil
    }

    next := n.closestPrecedingNodeLocked(args.ID)
    reply.Found = false
    reply.Node = next
    return nil
}

func (n *Node) GetPredecessor(_ *GetPredecessorArgs, reply *GetPredecessorReply) error {
    n.mu.Lock()
    defer n.mu.Unlock()
    reply.Predecessor = n.Predecessor
    return nil
}

func (n *Node) Notify(args *NotifyArgs, _ *NotifyReply) error {
    n.mu.Lock()
    defer n.mu.Unlock()

    if n.Predecessor == "" {
        n.Predecessor = args.Node
        return nil
    }

    predID := HashAddress(n.Predecessor)
    candID := HashAddress(args.Node)

    if between(predID, candID, n.ID, false) {
        n.Predecessor = args.Node
    }
    return nil
}

func (n *Node) GetSuccessors(_ *GetSuccessorsArgs, reply *GetSuccessorsReply) error {
    n.mu.Lock()
    defer n.mu.Unlock()
    reply.Successors = append([]NodeAddress{}, n.Successors...)
    return nil
}

func (n *Node) Ping(_ *PingArgs, reply *PingReply) error {
    *reply = PingReply{}
    return nil
}

// RPCStoreFile: 作为 RPC 暴露，真正把文件写到本节点存储
func (n *Node) RPCStoreFile(args *StoreFileArgs, _ *StoreFileReply) error {
    if n.Store == nil {
        return fmt.Errorf("no filestore configured")
    }
    if err := n.Store.Put(Key(args.Name), args.Content); err != nil {
        return err
    }
    return nil
}

func (n *Node) GetFile(args *LookupFileArgs, reply *LookupFileReply) error {
    if n.Store == nil {
        reply.Found = false
        return nil
    }
    data, ok, err := n.Store.Get(Key(args.Name))
    if err != nil {
        return err
    }
    reply.Found = ok
    if ok {
        reply.Content = data
    }
    return nil
}

// ---------- Node 内部辅助 ----------

func (n *Node) getSuccessorLocked() NodeAddress {
    if len(n.Successors) == 0 {
        return ""
    }
    if n.Successors[0] == "" {
        return ""
    }
    return n.Successors[0]
}

func (n *Node) closestPrecedingNodeLocked(id *big.Int) NodeAddress {
    for i := n.M; i >= 1; i-- {
        if i >= len(n.Finger) {
            continue
        }
        addr := n.Finger[i]
        if addr == "" {
            continue
        }
        fid := HashAddress(addr)
        if between(n.ID, fid, id, false) {
            return addr
        }
    }
    succ := n.getSuccessorLocked()
    if succ != "" {
        return succ
    }
    return n.Address
}

func (n *Node) create() {
    n.mu.Lock()
    defer n.mu.Unlock()

    n.Predecessor = ""
    for i := range n.Finger {
        n.Finger[i] = ""
    }
    for i := range n.Successors {
        n.Successors[i] = ""
    }
    n.Successors[0] = n.Address
}

func (n *Node) stabilize() {
    n.mu.Lock()
    succ := n.getSuccessorLocked()
    self := n.Address
    n.mu.Unlock()

    if succ == "" || succ == self {
        return
    }

    var preReply GetPredecessorReply
    err := call(string(succ), "Node.GetPredecessor", &GetPredecessorArgs{}, &preReply)
    if err == nil && preReply.Predecessor != "" {
        x := preReply.Predecessor
        n.mu.Lock()
        succID := HashAddress(succ)
        xID := HashAddress(x)
        if between(n.ID, xID, succID, false) {
            n.Successors[0] = x
            succ = x
        }
        n.mu.Unlock()
    }

    var succListReply GetSuccessorsReply
    if err := call(string(succ), "Node.GetSuccessors", &GetSuccessorsArgs{}, &succListReply); err == nil {
        n.mu.Lock()
        newList := make([]NodeAddress, 0, len(n.Successors))
        newList = append(newList, succ)
        for _, s := range succListReply.Successors {
            if len(newList) >= len(n.Successors) {
                break
            }
            if s != "" && s != self && s != succ {
                newList = append(newList, s)
            }
        }
        for len(newList) < len(n.Successors) {
            newList = append(newList, "")
        }
        n.Successors = newList
        n.mu.Unlock()
    }

    _ = call(string(succ), "Node.Notify", &NotifyArgs{Node: self}, &NotifyReply{})
}

func (n *Node) fixFingers() {
    n.mu.Lock()
    if n.nextFinger < 1 || n.nextFinger >= n.M {
        n.nextFinger = 1
    } else {
        n.nextFinger++
    }
    idx := n.nextFinger
    nID := new(big.Int).Set(n.ID)
    n.mu.Unlock()

    exp := new(big.Int).Exp(two, big.NewInt(int64(idx-1)), nil)
    start := new(big.Int).Add(nID, exp)
    start.Mod(start, hashMod)

    succAddr, err := findSuccessorIterative(n.Address, start)
    if err != nil {
        return
    }

    n.mu.Lock()
    if idx < len(n.Finger) {
        n.Finger[idx] = succAddr
    }
    n.mu.Unlock()
}

func (n *Node) checkPredecessor() {
    n.mu.Lock()
    pred := n.Predecessor
    n.mu.Unlock()

    if pred == "" {
        return
    }

    var reply PingReply
    err := call(string(pred), "Node.Ping", &PingArgs{}, &reply)
    if err != nil {
        n.mu.Lock()
        n.Predecessor = ""
        n.mu.Unlock()
    }
}

// ---------- 给 CLI 用的高层接口 ----------

// LookupFile: 根据文件名，用 Chord 找 owner，再 RPC 拿内容
func (n *Node) LookupFile(name string) (owner NodeAddress, keyHex string, content []byte, found bool, err error) {
    keyID := hashString(name)
    succ, err := findSuccessorIterative(n.Address, keyID)
    if err != nil {
        return "", "", nil, false, err
    }
    var reply LookupFileReply
    err = call(string(succ), "Node.GetFile", &LookupFileArgs{Name: name}, &reply)
    if err != nil {
        return succ, FormatID(keyID), nil, false, err
    }
    return succ, FormatID(keyID), reply.Content, reply.Found, nil
}

// StoreFile: 根据文件名 hash 找 owner，通过 RPC 把内容存过去
func (n *Node) StoreFile(name string, content []byte) (owner NodeAddress, keyHex string, err error) {
    keyID := hashString(name)
    succ, err := findSuccessorIterative(n.Address, keyID)
    if err != nil {
        return "", "", err
    }
    var reply StoreFileReply
    err = call(string(succ), "Node.RPCStoreFile", &StoreFileArgs{Name: name, Content: content}, &reply)
    if err != nil {
        return succ, "", err
    }
    return succ, FormatID(keyID), nil
}

// PrintState: basic 要求的状态打印
func (n *Node) PrintState() {
    n.mu.Lock()
    defer n.mu.Unlock()

    fmt.Println("=== Node State ===")
    fmt.Printf("Address: %s\n", n.Address)
    fmt.Printf("ID:      %s\n", FormatID(n.ID))
    fmt.Printf("ID full:  %040x\n", n.ID)

    fmt.Println("-- Predecessor --")
    if n.Predecessor == "" {
        fmt.Println("none")
    } else {
        fmt.Printf("%s (id=%s)\n", n.Predecessor, FormatID(HashAddress(n.Predecessor)))
    }

    fmt.Println("-- Successors --")
    for i, s := range n.Successors {
        if s == "" {
            fmt.Printf("[%d]: <empty>\n", i)
        } else {
            fmt.Printf("[%d]: %s (id=%s)\n", i, s, FormatID(HashAddress(s)))
        }
    }

    fmt.Println("-- Finger table (non-empty only) --")
    for i := 1; i < len(n.Finger); i++ {
        if n.Finger[i] != "" {
            fmt.Printf("[%d]: %s (id=%s)\n", i, n.Finger[i], FormatID(HashAddress(n.Finger[i])))
        }
    }

    fmt.Println("-- Stored files --")
    if n.Store == nil {
        fmt.Println("<no filestore>")
    } else {
        keys := n.Store.List()
        if len(keys) == 0 {
            fmt.Println("<none>")
        } else {
            for _, k := range keys {
                fmt.Println(k)
            }
        }
    }
    fmt.Println("==================")
}

// 给 main 用的小工具
func (n *Node) AddressString() string { return string(n.Address) }
func (n *Node) ShortID() string       { return FormatID(n.ID) }

// ---------- 包内 RPC helper ----------

func findSuccessorIterative(start NodeAddress, id *big.Int) (NodeAddress, error) {
    current := start
    for i := 0; i < maxSteps; i++ {
        var reply FindSuccessorReply
        err := call(string(current), "Node.FindSuccessor", &FindSuccessorArgs{ID: id}, &reply)
        if err != nil {
            return "", err
        }
        if reply.Node == "" {
            return "", fmt.Errorf("empty node in reply")
        }
        if reply.Found {
            return reply.Node, nil
        }
        current = reply.Node
    }
    return "", fmt.Errorf("lookup exceeded max steps")
}

func call(address, method string, request interface{}, reply interface{}) error {
    client, err := rpc.Dial("tcp", address)
    if err != nil {
        return err
    }
    defer func() {
        if cerr := client.Close(); cerr != nil {
            log.Printf("rpc client close error: %v", cerr)
        }
    }()
    return client.Call(method, request, reply)
}
