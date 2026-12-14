// Terraform checks for *.tf files: firewall rules that open an administration or database port to
// the whole internet, public storage buckets, publicly reachable databases, encryption explicitly
// turned off, and literal credentials. Only literal values count; references, variables and
// interpolated strings are skipped because their value is not known from the file.
import { parseHcl } from './hcl.js';
import type { HclAttribute, HclBlock, HclValue } from './hcl.js';
import { isPlaceholderValue, isSecretKey, redactedValueNote } from './secret-values.js';
import type { FileFinding } from '../types/file-finding.js';

const terraformName = /\.tf$/i;
const adminPorts: ReadonlyArray<readonly [number, string]> = [
  [22, 'SSH'],
  [1433, 'SQL Server'],
  [1521, 'Oracle'],
  [3306, 'MySQL'],
  [3389, 'RDP'],
  [5432, 'PostgreSQL'],
  [6379, 'Redis'],
  [27017, 'MongoDB'],
];
const highestPort = 65535;
const worldCidrs = new Set(['0.0.0.0/0', '::/0']);
const azureAnySource = new Set(['*', '0.0.0.0/0', '::/0', 'internet', 'any']);
const awsAllProtocols = new Set(['-1', 'all']);
const awsTcpProtocols = new Set(['tcp', '6']);
const publicAcls = new Set(['public-read', 'public-read-write', 'authenticated-read']);
const publicAccessBlockSettings = [
  'block_public_acls',
  'block_public_policy',
  'ignore_public_acls',
  'restrict_public_buckets',
];
const gcsPublicMembers = new Set(['allusers', 'allauthenticatedusers']);
const gcsAccessControls = new Set([
  'google_storage_bucket_access_control',
  'google_storage_default_object_access_control',
  'google_storage_object_access_control',
]);
const publicDatabaseTypes = new Set([
  'aws_db_instance',
  'aws_dms_replication_instance',
  'aws_rds_cluster_instance',
  'aws_redshift_cluster',
]);
const azureDatabaseFirewall =
  /^azurerm_(?:mssql|sql|postgresql|postgresql_flexible_server|mysql|mysql_flexible_server|mariadb)_firewall_rule$/;
const encryptionSwitches = new Set(['encrypted', 'storage_encrypted', 'at_rest_encryption_enabled']);
// Resource and module arguments that hold a credential, besides any name ending in _password or
// _secret; provider arguments use isSecretKey instead.
const credentialArguments = new Set([
  'admin_password',
  'administrator_login_password',
  'api_key',
  'api_token',
  'auth_token',
  'client_secret',
  'master_password',
  'password',
  'root_password',
  'secret_key',
  'secret_string',
]);

function isCredentialArgument(name: string): boolean {
  return credentialArguments.has(name) || /_(?:password|secret)$/.test(name);
}

function isTerraformFile(file: string): boolean {
  return terraformName.test(file.split(/[\\/]/).at(-1) ?? '');
}

function literalString(value: HclValue | undefined): string | undefined {
  return value?.kind === 'string' && value.literal ? value.value : undefined;
}

function literalStrings(value: HclValue | undefined): string[] {
  if (value?.kind === 'list') return value.items.flatMap((item) => literalStrings(item));
  const text = literalString(value);
  return text === undefined ? [] : [text];
}

function literalNumber(value: HclValue | undefined): number | undefined {
  if (value?.kind === 'number') return value.value;
  const text = literalString(value);
  return text !== undefined && /^-?\d+$/.test(text) ? Number(text) : undefined;
}

function literalBool(value: HclValue | undefined): boolean | undefined {
  if (value?.kind === 'bool') return value.value;
  const text = literalString(value);
  return text === 'true' || text === 'false' ? text === 'true' : undefined;
}

function attribute(block: HclBlock, name: string): HclAttribute | undefined {
  return block.attributes.get(name);
}

function childBlocks(block: HclBlock, type: string): HclBlock[] {
  return block.blocks.filter((child) => child.type === type);
}

function portsIn(from: number, to: number): string[] {
  return adminPorts.filter(([port]) => port >= from && port <= to).map(([port, name]) => `${port} (${name})`);
}

// "22", "1000-2000" or "*" as an inclusive port range.
function portRange(text: string): [number, number] | undefined {
  if (text === '*') return [0, highestPort];
  const match = /^(\d+)(?:-(\d+))?$/.exec(text.trim());
  return match ? [Number(match[1]), Number(match[2] ?? match[1])] : undefined;
}

function openPortFinding(at: HclAttribute, resource: string, ports: readonly string[]): FileFinding {
  return {
    ruleId: 'terraform-admin-port-open-to-world',
    line: at.line,
    column: at.column,
    message: `${resource} allows inbound traffic from any address to port ${ports.join(', ')}. Restrict the source to known networks, or reach the host through a bastion, VPN or session manager.`,
  };
}

// AWS ingress: an inline ingress block, an aws_security_group_rule or an
// aws_vpc_security_group_ingress_rule.
function awsIngressFinding(rule: HclBlock, resource: string, protocolName: string, cidrNames: readonly string[]) {
  const protocol =
    literalString(rule.attributes.get(protocolName)?.value) ??
    literalNumber(rule.attributes.get(protocolName)?.value)?.toString();
  if (protocol === undefined) return undefined;
  const world = cidrNames
    .map((name) => attribute(rule, name))
    .find((at) => at && literalStrings(at.value).some((cidr) => worldCidrs.has(cidr)));
  if (!world) return undefined;
  let ports: string[];
  if (awsAllProtocols.has(protocol.toLowerCase())) ports = portsIn(0, highestPort);
  else if (awsTcpProtocols.has(protocol.toLowerCase())) {
    const from = literalNumber(attribute(rule, 'from_port')?.value);
    const to = literalNumber(attribute(rule, 'to_port')?.value);
    if (from === undefined || to === undefined) return undefined;
    ports = portsIn(from, to);
  } else return undefined;
  return ports.length ? openPortFinding(world, resource, ports) : undefined;
}

function addPortRanges(ports: Set<string>, texts: readonly string[]): void {
  for (const text of texts) {
    const range = portRange(text);
    if (range) for (const port of portsIn(...range)) ports.add(port);
  }
}

function gcpFirewallFinding(firewall: HclBlock, resource: string) {
  const direction = literalString(attribute(firewall, 'direction')?.value);
  if (direction !== undefined && direction.toUpperCase() !== 'INGRESS') return undefined;
  const sources = attribute(firewall, 'source_ranges');
  if (!sources || !literalStrings(sources.value).some((cidr) => worldCidrs.has(cidr))) return undefined;
  const ports = new Set<string>();
  for (const allow of childBlocks(firewall, 'allow')) {
    const protocol = literalString(attribute(allow, 'protocol')?.value)?.toLowerCase();
    if (protocol !== 'tcp' && protocol !== 'all') continue;
    const portList = attribute(allow, 'ports');
    if (!portList) {
      for (const port of portsIn(0, highestPort)) ports.add(port);
      continue;
    }
    addPortRanges(ports, literalStrings(portList.value));
  }
  return ports.size ? openPortFinding(sources, resource, [...ports]) : undefined;
}

function azureRuleFinding(rule: HclBlock, resource: string) {
  const lower = (name: string) => literalString(attribute(rule, name)?.value)?.toLowerCase();
  if (lower('direction') !== 'inbound' || lower('access') !== 'allow') return undefined;
  const protocol = lower('protocol');
  if (protocol !== 'tcp' && protocol !== '*') return undefined;
  const source = ['source_address_prefix', 'source_address_prefixes']
    .map((name) => attribute(rule, name))
    .find((at) => at && literalStrings(at.value).some((prefix) => azureAnySource.has(prefix.toLowerCase())));
  if (!source) return undefined;
  const ports = new Set<string>();
  for (const name of ['destination_port_range', 'destination_port_ranges'])
    addPortRanges(ports, literalStrings(attribute(rule, name)?.value));
  return ports.size ? openPortFinding(source, resource, [...ports]) : undefined;
}

function openPortFindings(resource: HclBlock, type: string, name: string): Array<FileFinding | undefined> {
  const label = `${type}.${name}`;
  switch (type) {
    case 'aws_security_group':
    case 'aws_default_security_group':
      return childBlocks(resource, 'ingress').map((rule) =>
        awsIngressFinding(rule, label, 'protocol', ['cidr_blocks', 'ipv6_cidr_blocks']),
      );
    case 'aws_security_group_rule':
      return literalString(attribute(resource, 'type')?.value) === 'ingress'
        ? [awsIngressFinding(resource, label, 'protocol', ['cidr_blocks', 'ipv6_cidr_blocks'])]
        : [];
    case 'aws_vpc_security_group_ingress_rule':
      return [awsIngressFinding(resource, label, 'ip_protocol', ['cidr_ipv4', 'cidr_ipv6'])];
    case 'google_compute_firewall':
      return [gcpFirewallFinding(resource, label)];
    case 'azurerm_network_security_rule':
      return [azureRuleFinding(resource, label)];
    case 'azurerm_network_security_group':
      return childBlocks(resource, 'security_rule').map((rule) => azureRuleFinding(rule, label));
    default:
      return [];
  }
}

function publicStorage(
  at: HclAttribute | undefined,
  label: string,
  detail: string,
  consequence = 'anyone on the internet can read its objects',
): FileFinding[] {
  if (!at) return [];
  return [
    {
      ruleId: 'terraform-storage-bucket-public',
      line: at.line,
      column: at.column,
      message: `${label} ${detail}, so ${consequence}. Keep the bucket private and serve public files through a CDN or signed URLs.`,
    },
  ];
}

function publicStorageFindings(resource: HclBlock, type: string, name: string): FileFinding[] {
  const label = `${type}.${name}`;
  if (type === 'aws_s3_bucket' || type === 'aws_s3_bucket_acl') {
    const acl = attribute(resource, 'acl');
    const value = literalString(acl?.value);
    return value && publicAcls.has(value) ? publicStorage(acl, label, `grants the "${value}" canned ACL`) : [];
  }
  if (type === 'aws_s3_bucket_public_access_block' || type === 'aws_s3_account_public_access_block') {
    const disabled = publicAccessBlockSettings
      .map((setting) => attribute(resource, setting))
      .filter((at): at is HclAttribute => at !== undefined && literalBool(at.value) === false);
    return disabled.length
      ? publicStorage(
          disabled[0],
          label,
          `turns off ${disabled.map((at) => at.name).join(', ')}`,
          'a public ACL or bucket policy is no longer blocked and can expose its objects',
        )
      : [];
  }
  if (type === 'google_storage_bucket_iam_member' || type === 'google_storage_bucket_iam_binding') {
    const members = attribute(resource, type.endsWith('member') ? 'member' : 'members');
    const member = literalStrings(members?.value).find((value) => gcsPublicMembers.has(value.toLowerCase()));
    return member ? publicStorage(members, label, `grants a role to ${member}`) : [];
  }
  if (gcsAccessControls.has(type)) {
    const entity = attribute(resource, 'entity');
    const value = literalString(entity?.value);
    return value && gcsPublicMembers.has(value.toLowerCase())
      ? publicStorage(entity, label, `grants access to ${value}`)
      : [];
  }
  if (type === 'azurerm_storage_container') {
    const access = attribute(resource, 'container_access_type');
    const value = literalString(access?.value);
    return value === 'blob' || value === 'container'
      ? publicStorage(access, label, `sets anonymous "${value}" access`)
      : [];
  }
  return [];
}

function publicDatabase(at: HclAttribute, label: string, detail: string): FileFinding {
  return {
    ruleId: 'terraform-database-publicly-accessible',
    line: at.line,
    column: at.column,
    message: `${label} ${detail}. Keep the database on private subnets and connect through the application network, a VPN or a bastion.`,
  };
}

function publicDatabaseFindings(resource: HclBlock, type: string, name: string): FileFinding[] {
  const label = `${type}.${name}`;
  if (publicDatabaseTypes.has(type)) {
    const flag = attribute(resource, 'publicly_accessible');
    return flag && literalBool(flag.value) === true ? [publicDatabase(flag, label, 'is publicly accessible')] : [];
  }
  if (type === 'google_sql_database_instance') {
    return childBlocks(resource, 'settings')
      .flatMap((settings) => childBlocks(settings, 'ip_configuration'))
      .flatMap((ipConfiguration) => childBlocks(ipConfiguration, 'authorized_networks'))
      .map((network) => attribute(network, 'value'))
      .filter((at): at is HclAttribute => at !== undefined && worldCidrs.has(literalString(at.value) ?? ''))
      .map((at) => publicDatabase(at, label, 'authorizes connections from any address'));
  }
  if (azureDatabaseFirewall.test(type)) {
    const start = attribute(resource, 'start_ip_address');
    const end = literalString(attribute(resource, 'end_ip_address')?.value);
    return start && literalString(start.value) === '0.0.0.0' && end === '255.255.255.255'
      ? [publicDatabase(start, label, 'allows connections from every IPv4 address')]
      : [];
  }
  return [];
}

// Every block of a resource, depth first, so nested block devices are included.
function* allBlocks(block: HclBlock): Generator<HclBlock> {
  yield block;
  for (const child of block.blocks) yield* allBlocks(child);
}

function encryptionFindings(resource: HclBlock, type: string, name: string): FileFinding[] {
  if (type === 'aws_ebs_encryption_by_default') {
    const enabled = attribute(resource, 'enabled');
    return enabled && literalBool(enabled.value) === false ? [encryptionFinding(enabled, `${type}.${name}`)] : [];
  }
  if (!type.startsWith('aws_')) return [];
  return [...allBlocks(resource)].flatMap((block) =>
    [...block.attributes.values()]
      .filter((at) => encryptionSwitches.has(at.name) && literalBool(at.value) === false)
      .map((at) => encryptionFinding(at, `${type}.${name}`)),
  );
}

function encryptionFinding(at: HclAttribute, label: string): FileFinding {
  return {
    ruleId: 'terraform-storage-encryption-disabled',
    line: at.line,
    column: at.column,
    message: `${label} sets ${at.name} = false, so its data is stored unencrypted at rest. Enable encryption, optionally with a customer-managed KMS key.`,
  };
}

function credentialFindings(block: HclBlock, label: string, isCredential: (name: string) => boolean): FileFinding[] {
  return [...allBlocks(block)].flatMap((inner) =>
    [...inner.attributes.values()].flatMap((at) => {
      const value = literalString(at.value);
      if (value === undefined || !isCredential(at.name) || /:\/\//.test(value) || isPlaceholderValue(value, at.name))
        return [];
      return [
        {
          ruleId: 'terraform-hardcoded-credential',
          line: at.line,
          column: at.column,
          message: `${label} sets ${at.name} to a literal value (${redactedValueNote(value)}). Pass it through a sensitive variable, an environment variable or a secret manager, and rotate the committed value.`,
        },
      ];
    }),
  );
}

function blockFindings(block: HclBlock): Array<FileFinding | undefined> {
  const [type = '', name = ''] = block.labels;
  if (block.type === 'locals') return credentialFindings(block, 'locals', isSecretKey);
  if (block.type === 'variable' && isSecretKey(type))
    return credentialFindings(block, `variable "${type}"`, (argument) => argument === 'default');
  if (block.type === 'provider') return credentialFindings(block, `provider "${type}"`, isSecretKey);
  if (block.type === 'module') return credentialFindings(block, `module "${type}"`, isCredentialArgument);
  if (block.type !== 'resource') return [];
  return [
    ...openPortFindings(block, type, name),
    ...publicStorageFindings(block, type, name),
    ...publicDatabaseFindings(block, type, name),
    ...encryptionFindings(block, type, name),
    ...credentialFindings(block, `${type}.${name}`, isCredentialArgument),
  ];
}

function checkTerraform(text: string): FileFinding[] {
  return parseHcl(text)
    .flatMap(blockFindings)
    .filter((finding): finding is FileFinding => finding !== undefined);
}

export { checkTerraform, isTerraformFile };
