import assert from 'node:assert/strict';
import test from 'node:test';
import { checkTerraform, isTerraformFile } from '../../lib/security/files/terraform.js';
import { scanProjectFiles } from '../../lib/security/files/index.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

function rules(text: string) {
  return checkTerraform(text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('only .tf files are Terraform sources', () => {
  for (const file of ['main.tf', 'infra/network.TF', 'modules\\db\\rds.tf']) assert.ok(isTerraformFile(file), file);
  for (const file of ['prod.tfvars', 'main.tf.json', 'terraform.tfstate', 'notes.tf.md'])
    assert.ok(!isTerraformFile(file), file);
});

test('admin and database ports open to any address are reported on the CIDR line', () => {
  const text = [
    'resource "aws_security_group" "bastion" {',
    '  ingress {',
    '    from_port   = 22',
    '    to_port     = 22',
    '    protocol    = "tcp"',
    '    cidr_blocks = ["0.0.0.0/0"]',
    '  }',
    '  ingress {',
    '    from_port        = 0',
    '    to_port          = 0',
    '    protocol         = "-1"',
    '    ipv6_cidr_blocks = ["::/0"]',
    '  }',
    '}',
    'resource "aws_security_group_rule" "pg" {',
    '  type        = "ingress"',
    '  from_port   = "5432"',
    '  to_port     = "5432"',
    '  protocol    = "tcp"',
    '  cidr_blocks = ["10.0.0.0/8", "0.0.0.0/0"]',
    '}',
    'resource "aws_vpc_security_group_ingress_rule" "rdp" {',
    '  ip_protocol = "tcp"',
    '  from_port   = 3389',
    '  to_port     = 3389',
    '  cidr_ipv4   = "0.0.0.0/0"',
    '}',
    'resource "google_compute_firewall" "ssh" {',
    '  source_ranges = ["0.0.0.0/0"]',
    '  allow {',
    '    protocol = "tcp"',
    '    ports    = ["80", "20-30"]',
    '  }',
    '}',
    'resource "azurerm_network_security_group" "nsg" {',
    '  security_rule {',
    '    direction                  = "Inbound"',
    '    access                     = "Allow"',
    '    protocol                   = "Tcp"',
    '    source_address_prefix      = "Internet"',
    '    destination_port_range     = "6379"',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'terraform-admin-port-open-to-world:6',
    'terraform-admin-port-open-to-world:12',
    'terraform-admin-port-open-to-world:20',
    'terraform-admin-port-open-to-world:26',
    'terraform-admin-port-open-to-world:29',
    'terraform-admin-port-open-to-world:40',
  ]);
  assert.match(checkTerraform(text)[0].message, /aws_security_group\.bastion .*22 \(SSH\)/);
});

test('web ports, private sources, egress, UDP and variables are not open admin ports', () => {
  const text = [
    'resource "aws_security_group" "web" {',
    '  ingress {',
    '    from_port   = 80',
    '    to_port     = 443',
    '    protocol    = "tcp"',
    '    cidr_blocks = ["0.0.0.0/0"]',
    '  }',
    '  ingress {',
    '    from_port   = 22',
    '    to_port     = 22',
    '    protocol    = "tcp"',
    '    cidr_blocks = ["10.0.0.0/8"]',
    '  }',
    '  ingress {',
    '    from_port   = 22',
    '    to_port     = 22',
    '    protocol    = "tcp"',
    '    cidr_blocks = var.allowed_cidrs',
    '  }',
    '  ingress {',
    '    from_port   = var.ssh_port',
    '    to_port     = var.ssh_port',
    '    protocol    = "tcp"',
    '    cidr_blocks = ["0.0.0.0/0"]',
    '  }',
    '  ingress {',
    '    from_port   = 3389',
    '    to_port     = 3389',
    '    protocol    = "udp"',
    '    cidr_blocks = ["0.0.0.0/0"]',
    '  }',
    '  egress {',
    '    from_port   = 0',
    '    to_port     = 0',
    '    protocol    = "-1"',
    '    cidr_blocks = ["0.0.0.0/0"]',
    '  }',
    '}',
    'resource "aws_security_group_rule" "out" {',
    '  type        = "egress"',
    '  from_port   = 22',
    '  to_port     = 22',
    '  protocol    = "tcp"',
    '  cidr_blocks = ["0.0.0.0/0"]',
    '}',
    'resource "google_compute_firewall" "out" {',
    '  direction          = "EGRESS"',
    '  source_ranges      = ["0.0.0.0/0"]',
    '  allow {',
    '    protocol = "tcp"',
    '  }',
    '}',
    'resource "azurerm_network_security_rule" "deny" {',
    '  direction              = "Inbound"',
    '  access                 = "Deny"',
    '  protocol               = "*"',
    '  source_address_prefix  = "*"',
    '  destination_port_range = "*"',
    '}',
    '# ingress { cidr_blocks = ["0.0.0.0/0"] from_port = 22 }',
  ].join('\n');
  assert.deepEqual(rules(text), []);
});

test('public buckets and containers are reported, private ones pass', () => {
  const text = [
    'resource "aws_s3_bucket" "legacy" {',
    '  bucket = "assets"',
    '  acl    = "public-read"',
    '}',
    'resource "aws_s3_bucket_acl" "logs" {',
    '  acl = "public-read-write"',
    '}',
    'resource "aws_s3_bucket_public_access_block" "assets" {',
    '  block_public_acls       = true',
    '  block_public_policy     = false',
    '  ignore_public_acls      = true',
    '  restrict_public_buckets = false',
    '}',
    'resource "google_storage_bucket_iam_member" "viewer" {',
    '  role   = "roles/storage.objectViewer"',
    '  member = "allUsers"',
    '}',
    'resource "azurerm_storage_container" "media" {',
    '  container_access_type = "blob"',
    '}',
    'resource "aws_s3_bucket_acl" "private" {',
    '  acl = "private"',
    '}',
    'resource "aws_s3_bucket_public_access_block" "locked" {',
    '  block_public_acls   = true',
    '  block_public_policy = var.allow_public',
    '}',
    'resource "google_storage_bucket_iam_member" "team" {',
    '  member = "group:team@example.com"',
    '}',
    'resource "azurerm_storage_container" "private" {',
    '  container_access_type = "private"',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'terraform-storage-bucket-public:3',
    'terraform-storage-bucket-public:6',
    'terraform-storage-bucket-public:10',
    'terraform-storage-bucket-public:16',
    'terraform-storage-bucket-public:19',
  ]);
  assert.match(checkTerraform(text)[2].message, /block_public_policy, restrict_public_buckets/);
  assert.match(checkTerraform(text)[2].message, /no longer blocked/);
});

test('publicly accessible databases are reported, private and Azure-services-only rules pass', () => {
  const text = [
    'resource "aws_db_instance" "main" {',
    '  publicly_accessible = true',
    '}',
    'resource "google_sql_database_instance" "pg" {',
    '  settings {',
    '    ip_configuration {',
    '      authorized_networks {',
    '        name  = "anyone"',
    '        value = "0.0.0.0/0"',
    '      }',
    '      authorized_networks {',
    '        value = "203.0.113.0/24"',
    '      }',
    '    }',
    '  }',
    '}',
    'resource "azurerm_postgresql_firewall_rule" "all" {',
    '  start_ip_address = "0.0.0.0"',
    '  end_ip_address   = "255.255.255.255"',
    '}',
    'resource "azurerm_postgresql_firewall_rule" "azure" {',
    '  start_ip_address = "0.0.0.0"',
    '  end_ip_address   = "0.0.0.0"',
    '}',
    'resource "aws_db_instance" "replica" {',
    '  publicly_accessible = false',
    '}',
    'resource "aws_db_instance" "dynamic" {',
    '  publicly_accessible = var.public',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'terraform-database-publicly-accessible:2',
    'terraform-database-publicly-accessible:9',
    'terraform-database-publicly-accessible:18',
  ]);
});

test('encryption explicitly turned off is reported, including nested block devices', () => {
  const text = [
    'resource "aws_db_instance" "main" {',
    '  storage_encrypted = false',
    '}',
    'resource "aws_instance" "app" {',
    '  root_block_device {',
    '    encrypted = false',
    '  }',
    '}',
    'resource "aws_ebs_encryption_by_default" "account" {',
    '  enabled = false',
    '}',
    'resource "aws_ebs_volume" "data" {',
    '  encrypted = true',
    '}',
    'resource "aws_efs_file_system" "shared" {',
    '  creation_token = "shared"',
    '}',
    'resource "google_compute_disk" "data" {',
    '  encrypted = false',
    '}',
    'resource "aws_rds_cluster" "db" {',
    '  storage_encrypted = var.encrypt',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'terraform-storage-encryption-disabled:2',
    'terraform-storage-encryption-disabled:6',
    'terraform-storage-encryption-disabled:10',
  ]);
});

test('literal credentials in providers, resources and modules are reported, references pass', () => {
  const text = [
    'provider "aws" {',
    '  region     = "eu-west-1"',
    '  access_key = "AKIA4TQZ7EXAMPLQ"',
    '  secret_key = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYzz9Q2LwBn"',
    '}',
    'resource "aws_db_instance" "main" {',
    '  username = "admin"',
    '  password = "Rk7#vQ2!pLz9Wm"',
    '}',
    'module "db" {',
    '  source          = "./modules/db"',
    '  master_password = "Hq8$tN3@xVb6"',
    '}',
    'provider "azurerm" {',
    '  client_secret = var.client_secret',
    '  client_id     = "00000000-0000-0000-0000-000000000000"',
    '}',
    'provider "vault" {',
    '  token = "${var.vault_token}"',
    '}',
    'resource "aws_db_instance" "managed" {',
    '  password = data.aws_ssm_parameter.db.value',
    '}',
    'resource "aws_secretsmanager_secret" "db" {',
    '  name = "prod/db/password"',
    '}',
    'resource "aws_db_instance" "sample" {',
    '  password = "change-me-please"',
    '}',
    'provider "github" {',
    '  token = <<EOT',
    'ghp_Zx81Lm2Qa9Rt4Vw7Yb6Nc3Kd5Pe1Sf0Gh8Jk',
    'EOT',
    '}',
    'module "app" {',
    '  source         = "./modules/app"',
    '  db_password    = "Tz4!mWq9#Lc2Xv"',
    '  creation_token = "app-files-volume"',
    '  password_length = "16"',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'terraform-hardcoded-credential:3',
    'terraform-hardcoded-credential:4',
    'terraform-hardcoded-credential:8',
    'terraform-hardcoded-credential:12',
    'terraform-hardcoded-credential:31',
    'terraform-hardcoded-credential:37',
  ]);
  const messages = checkTerraform(text).map(({ message }) => message);
  assert.ok(messages.every((message) => !message.includes('Rk7#vQ2!pLz9Wm')));
  assert.equal(
    messages[2],
    'aws_db_instance.main sets password to a literal value (14 characters). Pass it through a sensitive variable, an environment variable or a secret manager, and rotate the committed value.',
  );
});

test('mixed lists retain literal members without inspecting opaque expressions', () => {
  const text = [
    'resource "aws_security_group" "bastion" {',
    '  ingress {',
    '    from_port = 22',
    '    to_port = 22',
    '    protocol = "tcp"',
    '    cidr_blocks = [var.office_cidr, "0.0.0.0/0"]',
    '  }',
    '}',
    'resource "google_storage_bucket_iam_binding" "public" {',
    '  members = [lookup(local.names, "x", "other"), "allUsers", sa.member]',
    '}',
    'resource "google_storage_bucket_iam_binding" "dynamic" {',
    '  members = [lookup(var.names, "allUsers"), var.public ? "allUsers" : "other"]',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), ['terraform-admin-port-open-to-world:6', 'terraform-storage-bucket-public:10']);
});

test('locals and credential variable defaults are checked and redacted', () => {
  const value = 'fixture' + 'P4ssw0rd42';
  const text = [
    'locals {',
    `  db_password = "${value}"`,
    '  jwt_secret = var.secret',
    '}',
    'variable "api_token" {',
    `  default = "${value}"`,
    '  sensitive = true',
    '}',
    `variable "region" { default = "${value}" }`,
    'variable "db_password" { default = "change-me" }',
  ].join('\n');
  assert.deepEqual(rules(text), ['terraform-hardcoded-credential:2', 'terraform-hardcoded-credential:6']);
  assert.ok(!JSON.stringify(checkTerraform(text)).includes(value));
});

test('comments, strings with braces, interpolation and heredocs do not confuse the reader', () => {
  const text = [
    '/* resource "aws_db_instance" "old" {',
    '  publicly_accessible = true',
    '} */',
    'locals {',
    '  policy = <<-POLICY',
    '    { "publicly_accessible": true } }',
    '  POLICY',
    '  name = "a}b{c ${lookup(var.m, "}")}"',
    '}',
    '// resource "aws_s3_bucket_acl" "x" { acl = "public-read" }',
    'resource "aws_db_instance" "main" {',
    '  tags = { Name = "db" }',
    '  publicly_accessible = true # temporary',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), ['terraform-database-publicly-accessible:13']);
});

test('the reader stays linear on adversarial input', () => {
  const inputs = [
    (scale: number) => 'resource "a" "b" {'.repeat(50_000 * scale),
    (scale: number) => '"${'.repeat(100_000 * scale),
    (scale: number) => 'x = [' + '['.repeat(100_000 * scale),
    (scale: number) => '<<EOT\n' + 'line\n'.repeat(100_000 * scale),
    (scale: number) => '/*'.repeat(100_000 * scale),
    (scale: number) => 'a b c d '.repeat(100_000 * scale),
  ];
  for (const input of inputs) {
    assertLinearTime((scale) => checkTerraform(input(scale)), input(1).slice(0, 20));
  }
});

test('the project scan reads Terraform files and reports them with HCL examples', (context) => {
  const root = tempProject(context, {
    'infra/main.tf': 'resource "aws_db_instance" "main" {\n  publicly_accessible = true\n}\n',
  });
  const finding = scanProjectFiles([root]).findings.find(
    ({ ruleId }) => ruleId === 'terraform-database-publicly-accessible',
  );
  assert.equal(finding?.line, 2);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'hcl');
});
