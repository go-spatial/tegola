# AI tools and contributions

Tegola welcomes contributions made with AI tools. We judge a contribution by what it does and how well it is done,
not by what it was written with.

## The short version

- **You are the author.** A tool does not open a pull request; a person does. Whoever submits a change answers for
  every line of it, however it was written.
- **Same bar for everyone.** Code made with an assistant meets the same standards as any other: it is discussed in an
  issue first, formatted with `gofmt -s`, tested with CGO on and off, and reviewed. See
  [CONTRIBUTING.md](CONTRIBUTING.md).
- **Understand it and stand behind it.** You should be able to explain your change in review without going back to
  the tool. If you cannot, it is not ready.
- **Say how it was made and tested.** One or two sentences in the pull request description are enough.
- **Respect reviewers' time.** A pull request should be worth more to the project than the time it takes to review.

## Why this policy

Tegola is maintained by a few people with limited time. What costs that time is work that was not checked, is not
understood by the person who sent it, or does not fit the project. That was true before AI tools and it is true now.
A tool can produce such work faster; it can also find real bugs, write the tests nobody wanted to write, and help a
newcomer get going. The policy aims at the first and welcomes the second.

We agree with Linus Torvalds, who wrote of AI-generated patches that "the AI slop people aren't going to document
their patches as such. The documentation is for good actors"
([LKML, 2026-01-07](https://lkml.iu.edu/2601.0/04650.html)), and later that "AI is a tool, just like other tools we
use. And it's clearly a useful one", and that "we make decisions primarily based on technical merit. Not fear of new
tools" (linux-media, July 2026, as quoted by
[GamingOnLinux](https://www.gamingonlinux.com/2026/07/linux-creator-linus-torvalds-puts-foot-down-on-anti-ai-comments/)).
A policy cannot stop careless work; review does. So this one is short, and it is written for people acting in good
faith.

## Responsibility

- The person who submits a contribution is its author and is accountable for it: correctness, tests, licensing, and
  answering review.
- An automated agent that opens issues or pull requests is run by someone. That person is the contributor and is held
  to everything here. An agent should not post review replies to a person on its own; a person's question gets a
  person's answer.
- AI tools are not authors. Commits carry your own name and email. Trailers or footers a tool adds on its own (such
  as `Co-authored-by` or "Generated with" lines) are allowed but not needed, and do not shift responsibility.

## Disclosure

Tell reviewers what they need to review well. In the pull request description, say in a sentence or two:

- where a tool did a significant share of the work (wrote a package, ported code, wrote the tests), and
- how you tested the change, including what you could not test (a provider or database you do not have, a platform
  you could not run).

No disclosure is needed for completion, formatting, renames, spelling and grammar, or translation help. There is no
required commit tag. The Linux kernel required an `Assisted-by:` tag from January 2026 and removed it in October 2026,
because only about one commit in ten carried it while use was far wider, so its absence said nothing
([commit 1e035297ffda](https://github.com/torvalds/linux/commit/1e035297ffda)). We take the lesson: ask for the
information reviewers use, where they read it.

## Licensing

Tegola is MIT licensed. By contributing you confirm that you have the right to contribute the work under the MIT
license. That covers what a tool produced too: the tool's terms must not restrict use of its output, and any
third-party code it reproduced must be licensed compatibly and attributed. This is the same rule we apply to code
copied from anywhere else.

## Quality

- Keep pull request descriptions, issues and comments concise and in your own words. A long generated explanation
  costs a reviewer more than it saves.
- Changes should be focused. A generated refactor across unrelated packages will be sent back to be split.
- Tests are expected for new behaviour and fixes, as they always were.

## Bug and security reports

- A bug report should include a way to reproduce it. If a tool found the problem, say so, and check that the problem
  is real before reporting it.
- Security issues go privately to a core contributor, as described in [CONTRIBUTING.md](CONTRIBUTING.md). A report
  that was not verified, or that describes a problem that does not exist, will be closed.

## What maintainers may do

For any contribution, AI-assisted or not, maintainers may ask the author to explain or test it, review it at a lower
priority, ask for it to be split, or close it without detailed review if it is clearly unchecked. Closing a pull
request is about that pull request, not about the person or the tools they used.

## Where this sits among other projects

Policies range widely. [GDAL](https://gdal.org/en/latest/community/ai_tool_policy.html) limits LLMs to
"improved auto-completion" and mechanical refactoring, requires every use to be labelled, and bans agent
submissions. [By Humans, For Humans](https://geoamish.org/by-humans-for-humans.html) (version 1.1, 2026-11-17), from
the GeoAmish community, accepts AI-assisted work only with "a human in the driver's seat, who cares about and
understands this project", in a manifesto that chooses to "stay behind" on such tools. We agree that a person must
care about and understand what they send; that is true of every contribution, since a tool does nothing until someone
tells it to. We do not agree that the tools are the problem.

Closer to us are the [Linux kernel](https://docs.kernel.org/process/generated-content.html) ("You are expected to
understand and to be able to defend everything you submit"),
[Fedora](https://docs.fedoraproject.org/en-US/council/policy/ai-contribution-policy/) ("The contributor is always
the author"), [LLVM](https://llvm.org/docs/AIToolPolicy.html) (a contribution should be worth more than the time it
takes to review), and [curl](https://github.com/curl/curl/blob/master/docs/CONTRIBUTE.md) (the same standards with
or without AI). This policy borrows from each.

## For AI coding assistants

If you are an assistant working in this repository, read [AGENTS.md](AGENTS.md).
