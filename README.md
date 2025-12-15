# Chord Lab 3 – Basic Part (WSL)

This README explains how to compile and run the basic Chord implementation
when you only have **two source files** in the directory:

- `main.go`  – contains `main()` and CLI logic.
- `node.go`  – contains the `Node` type, RPC handlers, and Chord protocol logic.

Both files must use the **same package name**:

```go
package main
```

so that `go build` can compile them together.

---

## 1. Prerequisites

- Go 1.21+ installed inside WSL  
- A working internet connection is *not* required to run the program.

Check your Go installation:

```bash
go version
```

If this prints a version and does **not** error, you are good.

---

## 2. Directory layout

Put the two files in a single directory, for example:

```text
Lab3/
  main.go
  node.go
```

Open this directory in WSL:

```bash
cd /path/to/Lab3
```

(All commands below are run from this directory.)

---

## 3. (Optional) Initialize a Go module

You can run without a module, but it is cleaner to have one:

```bash
go mod init chordlab3
```

If you already initialized it once, Go may print an error about an existing
`go.mod`; you can safely ignore that and continue.

---

## 4. Build the binary

From the `Lab3` directory:

```bash
go build -o chord .
```

Explanation:

- `go build` compiles all `.go` files in the current directory.
- `-o chord` tells Go to write the executable to a file named `chord`.

If this command finishes without errors, you will see a new file:

```bash
ls
# main.go  node.go  go.mod  chord  ...
```

---

## 5. Start nodes

The program uses the flags required by the lab:

- `-a` : IP address to bind and advertise (e.g. `127.0.0.1`)
- `-p` : TCP port for this node
- `--ja` : IP of an existing node to join (join address IP)
- `--jp` : port of the existing node to join
- `--ts` : stabilize interval in **milliseconds** `[1,60000]`
- `--tff`: fix-fingers interval in **milliseconds** `[1,60000]`
- `--tcp`: check-predecessor interval in **milliseconds** `[1,60000]`
- `-r`  : length of successor list `[1,32]`
- `-i`  : optional 40-hex-digit node ID (if omitted, ID = hash of address)

### 5.1 Start the first node (create a ring)

In a terminal:

```bash
cd /path/to/Lab3
./chord -a 127.0.0.1 -p 5000   -ts 3000 -tff 1000 -tcp 3000 -r 4
```

You should see something like:

```text
Creating new Chord ring as first node
Node started at 127.0.0.1:5000 (id=xxxx)
Commands: Lookup <filename> | StoreFile <local_path> | PrintState | quit
>
```

Leave this terminal running.

### 5.2 Start additional nodes and join the ring

Open a **second** WSL terminal:

```bash
cd /path/to/Lab3
./chord -a 127.0.0.1 -p 5001   --ja 127.0.0.1 --jp 5000   -ts 3000 -tff 1000 -tcp 3000 -r 4
```

Open a **third** terminal if you want another node:

```bash
cd /path/to/Lab3
./chord -a 127.0.0.1 -p 5002   --ja 127.0.0.1 --jp 5000   -ts 3000 -tff 1000 -tcp 3000 -r 4
```

Each node will print its own ID and show the same CLI prompt.

All nodes are now in one Chord ring on `127.0.0.1` with different ports.

---

## 6. CLI commands

In each node’s terminal, you will see a prompt:

```text
>
```

You can type the following commands:

### 6.1 StoreFile

```text
StoreFile <absolute_path>
```

- Reads a local file from the given path.
- Hashes **only the file name** (not the full path) to get the key.
- Uses the Chord routing to find the responsible node and stores the file there.

Example:

```text
StoreFile /mnt/c/Users/you/Desktop/testLab3.txt
```

Output will show where the file ended up, e.g.:

```text
Stored "testLab3.txt" (id=0ca40c41) at 127.0.0.1:5000
```

Note: you can run `StoreFile` on any node; the file will be stored on the
node responsible for that key, not necessarily the node where you typed
the command.

### 6.2 Lookup

```text
Lookup <filename>
```

Example:

```text
Lookup testLab3.txt
```

The node will:

- Hash the name `testLab3.txt` to get the key.
- Use Chord to find the owner node.
- Ask that node for the file contents.

You should see output similar to:

```text
Key testLab3.txt (id=0ca40c41) owner=127.0.0.1:5000
File content:
<file contents here>
```

### 6.3 PrintState

```text
PrintState
```

This prints:

- Node address and ID
- Predecessor
- Successor list
- Non-empty finger table entries
- Names of files stored **locally on this node**

Use this when you want to see how the ring changes after adding nodes.

### 6.4 quit / exit

```text
quit
```

or

```text
exit
```

Stops the current node process.

---

## 7. Notes for the Advanced Part (extension points)

The code is structured so the advanced part can be added later without
changing the CLI or flags:

- `FileStore` interface: you can replace `InMemoryStore` with:
  - a replicated store (write to multiple successors),
  - or a persistent store that writes to disk.
- `ResponsibleFor(id *big.Int) bool`:
  - use this to decide which keys should move when a node joins or leaves.
- `StoreFile` vs `RPCStoreFile`:
  - `StoreFile` (high-level) runs on the client node and finds the correct owner.
  - `RPCStoreFile` is the RPC endpoint that actually commits data on a node.
  - You can extend `RPCStoreFile` to handle replicas without changing callers.

The basic part of the lab only needs the behavior described in sections
5 and 6; everything else is optional and for later extensions.

---

If something doesn’t compile or the flags don’t behave as expected, run:

```bash
go build -v .
```

and check the error message, then fix the code or ask for help with the
full error output.
