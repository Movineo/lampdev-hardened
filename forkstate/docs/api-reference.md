# Go API reference

The supported package is `github.com/Movineo/forkstate`. Applications do not
need to import `internal` packages.

```go
project, err := forkstate.CreateProject("./demo")
if err != nil {
    log.Fatal(err)
}

main, err := project.OpenBranch("main")
if err != nil {
    log.Fatal(err)
}
defer main.Close()

if err := main.Append(forkstate.Event{
    Type: "add",
    Key:  "balance",
    Value: 100,
}); err != nil {
    log.Fatal(err)
}

state, err := main.State()
if err != nil {
    log.Fatal(err)
}
fmt.Println(state["balance"])
```

`Project` supports creation/opening, branch forking, and promotion. `Branch`
supports append, event reads, current and historical state reconstruction,
comparison, history hashing, and close. Durable snapshots are available
through `CreateSnapshot`, `ListSnapshots`, `VerifySnapshot`, and
`ReconstructFromSnapshot`.

Applications can use the typed generic replay helper with their own state and
event types:

```go
type Machine struct{}

func (Machine) InitialState() int { return 0 }
func (Machine) Apply(state int, event int) (int, error) {
	return state + event, nil
}

state, err := forkstate.Replay(Machine{}, []int{10, -3})
```

This generic API currently provides deterministic in-process replay only.
Durable branching, snapshots, and transfer still use the validated integer-map
reference storage format. See the [custom application state example](../examples/custom-state/README.md)
for a runnable typed replay and independent what-if scenarios.

Returned states, events, changes, and metadata are copies. Callers may mutate
them without changing the runtime. Branch handles should be closed when no
longer needed. Durable `Project` and `Branch` operations use the integer-map
reference engine; custom state and event types are currently supported by
in-memory `Replay` only.
