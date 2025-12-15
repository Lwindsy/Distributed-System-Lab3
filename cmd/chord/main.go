package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"lab3/chord"
)

func main() {
	bindIP := flag.String("a", "", "bind IP address (advertised to others)")
	bindPort := flag.Int("p", 0, "bind TCP port")

	joinIP := flag.String("ja", "", "join address IP")
	joinPort := flag.Int("jp", 0, "join address port")

	ts := flag.Int("ts", 0, "stabilize interval ms [1,60000]")
	tff := flag.Int("tff", 0, "fix fingers interval ms [1,60000]")
	tcpInt := flag.Int("tcp", 0, "check predecessor interval ms [1,60000]")

	r := flag.Int("r", 1, "number of successors to maintain [1,32]")

	idOverride := flag.String("i", "", "optional hex ID (40 hex chars)")

	flag.Parse()

	if *bindIP == "" || *bindPort == 0 {
		log.Fatal("Must specify -a <ip> and -p <port>")
	}
	if *ts <= 0 || *ts > 60000 || *tff <= 0 || *tff > 60000 || *tcpInt <= 0 || *tcpInt > 60000 {
		log.Fatal("--ts, --tff, --tcp must be in [1,60000] ms")
	}
	if *r < 1 || *r > 32 {
		log.Fatal("-r must be in [1,32]")
	}
	if (*joinIP == "") != (*joinPort == 0) {
		log.Fatal("Either specify both --ja and --jp, or neither")
	}

	addrStr := fmt.Sprintf("%s:%d", *bindIP, *bindPort)

	node, err := chord.NewNode(addrStr, *r, *idOverride, chord.NewInMemoryStore())
	if err != nil {
		log.Fatal(err)
	}

	// 启动 RPC
	_, err = node.StartRPCServer()
	if err != nil {
		log.Fatal(err)
	}

	// create or join
	if *joinIP != "" {
		joinAddr := fmt.Sprintf("%s:%d", *joinIP, *joinPort)
		fmt.Println("Joining ring via", joinAddr)
		if err := node.Join(joinAddr); err != nil {
			log.Fatal("join failed:", err)
		}
	} else {
		fmt.Println("Creating new Chord ring as first node")
	}

	fmt.Printf("Node started at %s (id=%s)\n", node.AddressString(), node.ShortID())

	// 后台维护任务
	node.StartBackground(*ts, *tff, *tcpInt)

	// CLI
	scanner := bufio.NewScanner(os.Stdin)
	fmt.Println("Commands: Lookup <filename> | StoreFile <local_path> | PrintState | quit")

	for {
		fmt.Print("> ")
		if !scanner.Scan() {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		cmd := strings.ToLower(fields[0])

		switch cmd {
		case "lookup":
			if len(fields) != 2 {
				fmt.Println("Usage: Lookup <filename>")
				continue
			}
			name := fields[1]
			owner, keyHex, content, found, err := node.LookupFile(name)
			nodeID := chord.HashAddress(owner)
			if err != nil {
				fmt.Println("Lookup error:", err)
				continue
			}
			fmt.Printf("Key %s (id=%s)\n", name, keyHex)
			fmt.Printf("Owner node id=%s address=%s\n", chord.FormatID(nodeID), owner)
			if found {
				fmt.Printf("File content:\n%s\n", string(content))
			} else {
				fmt.Println("File not found on owner.")
			}

		case "storefile":
			if len(fields) != 2 {
				fmt.Println("Usage: StoreFile <local_path>")
				continue
			}
			path := fields[1]
			data, err := os.ReadFile(path)
			if err != nil {
				fmt.Println("Read error:", err)
				continue
			}
			name := filepath.Base(path)
			owner, keyHex, err := node.StoreFile(name, data)
			if err != nil {
				fmt.Println("Store error:", err)
				continue
			}
			fmt.Printf("Stored %q (id=%s) at %s\n", name, keyHex, owner)

		case "printstate":
			node.PrintState()

		case "quit", "exit":
			fmt.Println("Exiting...")
			return

		default:
			fmt.Println("Unknown command. Supported: Lookup / StoreFile / PrintState / quit")
		}
	}
}
