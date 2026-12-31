# 0005 · What trun does not know does not wait for its project

**State:** accepted · **Date:** 2026-12-31 · **Spec:** [0016](../specs/0016-wait-only-for-cores.md)

It amends [0003](0003-lock-by-resource.md): only the jobs that use the same thing still wait for each other, but what is
unknown is no longer supposed to use it.

## Context

With 0003, anything trun did not know went one at a time in its project, just in case. With several agents, each in its
worktree, that was 83 % of the wait: a script of an hour that hardly used a core kept back all the others, with two
thirds of the machine free. What does clash, when it does, is nearly always a port, a database or a file of the folder.

## Decision

A job waits only for cores, CPU and memory, unless it is known to share something with another one. trun knows it in
three ways, and none of them depends on a project:

- **By the tool:** the ones that use the database of the project, its browser, a device or its dependencies wait for their
  own kind; and in one folder, the ones that write the same thing or need it whole.
- **By what it does:** trun looks at which ports each command opens and remembers them. Two that open the same one wait for
  each other, whatever their projects.
- **By what the project says,** with `[uses]`, which rules over the other two, but not over what is of the folder.

What is not known beforehand is still found out: a doubtful result is repeated alone (0003). If one of the two is
unknown, a clash does not keep them apart: only its port is learnt.

## Alternatives discarded

- **Overlapping only between different worktrees:** more than half of the wait was between jobs of one folder.
- **Rules or settings for each project:** trun has to be good for any of them as it comes.
- **Changing the projects,** with a free port for each test: it does not belong to trun.

## Consequences

- With the same history, the wait goes from 65.2 h to 23.5 h, and the longest from 106 to 21 minutes. As it was built, to
  24.1 h.
- The first time two commands coincide on a port, one of them fails or reads the server of the other: the summary says it,
  and from then on they wait for each other.
- Two scripts that share something trun does not see, such as a database, may get in each other's way until the project
  declares it.
- More jobs at once take more memory: the brake is still the one of 0003.
