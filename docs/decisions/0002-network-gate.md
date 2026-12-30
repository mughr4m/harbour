# 0002: How a run reaches the internet

- Status: accepted
- Date: 2026-12-30
- Issue: [#4](https://github.com/mughr4m/harbour/issues/4)

## Context

Untrusted code with network access can steal data or attack devices on the owner's network. Each engine for virtual machines restricts traffic in its own way, so a rule that depends on one engine would not work with another.

## Options

- A normal network card with firewall rules on the host. Most tools work unchanged, but one mistake in the rules opens the network.
- The restrictions of the engine. This needs little work, but it ties Harbour to that engine.
- No network card. Approved traffic uses a private channel to a gate outside the machine. Nothing gets out by default, but a tool that ignores proxy settings has no connection.

## Decision

The third option. A connection takes this path:

1. The program in a step connects to a proxy on `127.0.0.1` inside the machine. Harbour sets the usual variables, such as `HTTPS_PROXY`.
2. A small relay inside the machine passes the connection on through a private socket. It makes no decisions.
3. The gate runs outside the machine, in the process of the run. It reads the name and port of the site and compares them with the sites of the current step.
4. The gate looks up the name itself. It refuses addresses of this computer, of private networks and of other special ranges, and connects to exactly the address that it checked.
5. When the step ends, the gate closes and all its connections end. Before a step with other sites starts, every process that is left in the machine is stopped.

A refused site is shown as a warning with the names of the step and the site, and it is saved in the result.

### Protocols

| Traffic | Behavior |
|:--|:--|
| HTTPS, and other TCP traffic through the proxy method `CONNECT` | Works for a named site on ports 80 and 443, or on the port that the recipe names. The gate sees the name of the site and not the content |
| Plain HTTP | Works for a named site. The gate builds the request again, so the `Host` header cannot name another site |
| UDP, HTTP/3 and ping | Not possible |
| A tool that ignores proxy settings | It has no connection and reports its own network error. Harbour cannot name the site in this case, because the attempt never reaches the gate |

### Special cases

- **DNS:** the machine has no name server. Only the gate looks up names, so a lookup cannot carry data out.
- **IPv6:** the machine has no address of either kind outside itself. The gate applies the same rules to IPv4 and IPv6, including IPv4 addresses written inside IPv6 addresses.
- **Redirects:** the gate does not follow them. The program receives the answer and asks for the new address, which is checked like any other.
- **Containers inside the machine:** they have no network card either. A container has its own `127.0.0.1`, so it does not reach the proxy without further settings. This has not been tested and is part of [#11](https://github.com/mughr4m/harbour/issues/11).

### Attempts to get around the gate

Another engine has to pass the same attempts before Harbour uses it:

| Attempt | Tested today |
|:--|:--|
| Connect directly to the internet, the host and the addresses of the local network | Yes, in a real machine |
| Find a network card, or look up a name with an outside name server | Yes, in a real machine |
| Ask the proxy for the host or for an address in the local network | Yes, in a real machine |
| Name a site that leads to a private address | Yes, with the gate alone |
| Send a different `Host` header, a broken request or a very long one | Yes, with the gate alone |
| Leave a process behind that uses the site of an earlier step | Yes, in a real machine |
| Change, hide or stop the helper as the administrator of the machine | Yes, in a real machine |
| Reach another virtual machine that runs at the same time | No |
| Get out from a container inside the machine | No |

## Consequences

- The rules do not depend on the engine. An engine only has to start a machine without a network card and offer a private socket.
- An approved site can receive anything that the step can read, because the content is encrypted. The owner has to review the sites of a recipe like code.
- Steps that run at the same time must have the same sites. A process can hide from the cleanup while other steps are running, so different sites could not be kept apart.
- A step with `root: true` has more ways to interfere with the cleanup. All steps of such a recipe should be treated as if they shared one list of sites.
- The images of the machines are downloaded by the engine on the host, outside this gate.
