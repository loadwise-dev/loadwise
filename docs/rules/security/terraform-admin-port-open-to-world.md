---
id: terraform-admin-port-open-to-world
title: terraform-admin-port-open-to-world
description: "A Terraform firewall rule opens an SSH, RDP or database port to every internet address."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An inbound rule in a `.tf` file that accepts `0.0.0.0/0` or `::/0` on SSH (22), RDP (3389) or a database port: MySQL (3306), PostgreSQL (5432), SQL Server (1433), Oracle (1521), MongoDB (27017) or Redis (6379). A port range or an all-protocols rule that covers one of these ports counts too. Internet-wide scanners try these ports within minutes of a host coming up, so an exposed port gets brute-forced or probed for known vulnerabilities. The finding sits on the line that sets the open source range.

Checked resources: `aws_security_group` and `aws_default_security_group` `ingress` blocks, `aws_security_group_rule` with `type = "ingress"`, `aws_vpc_security_group_ingress_rule`, `google_compute_firewall` (ingress, TCP or all protocols, with `ports` or no ports) and Azure `azurerm_network_security_rule` and inline `security_rule` blocks that allow inbound TCP from `*`, `Internet`, `Any` or `0.0.0.0/0`.

Not flagged: ports 80 and 443 and other ranges that miss these ports, private or specific source ranges, egress rules, UDP-only rules, Azure `Deny` rules, and any port, protocol or source range set from a variable, a local value or an interpolated string, because the file does not show its value. Rules written as a list attribute (`ingress = [...]`) instead of blocks are not read.

```hcl
ingress {
  from_port   = 22
  to_port     = 22
  protocol    = "tcp"
  cidr_blocks = [var.admin_cidr]
}
```

By default the rule shows every finding that has no other reason to be hidden. The rest, such as test and example files, appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. The rule lets every internet address reach an administration or database port. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "terraform-admin-port-open-to-world": "off" }
}
```
