// Terraform checks for *.tf files: firewall rules that open an administration or database port to the whole internet,
// public storage buckets, publicly reachable databases, encryption explicitly turned off, and literal credentials.
// Only literal values count; references, variables and interpolated strings are skipped because their value is not
// known from the file.
package filesinjection

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

type adminPort struct {
	port int
	name string
}

var adminPorts = []adminPort{
	{22, "SSH"},
	{1433, "SQL Server"},
	{1521, "Oracle"},
	{3306, "MySQL"},
	{3389, "RDP"},
	{5432, "PostgreSQL"},
	{6379, "Redis"},
	{27017, "MongoDB"},
}

const highestPort = 65535

var (
	worldCidrs          = jskit.NewSet("0.0.0.0/0", "::/0")
	azureAnySource      = jskit.NewSet("*", "0.0.0.0/0", "::/0", "internet", "any")
	awsAllProtocols     = jskit.NewSet("-1", "all")
	awsTcpProtocols     = jskit.NewSet("tcp", "6")
	publicAcls          = jskit.NewSet("public-read", "public-read-write", "authenticated-read")
	gcsPublicMembers    = jskit.NewSet("allusers", "allauthenticatedusers")
	encryptionSwitches  = jskit.NewSet("encrypted", "storage_encrypted", "at_rest_encryption_enabled")
	gcsAccessControls   = jskit.NewSet("google_storage_bucket_access_control", "google_storage_default_object_access_control", "google_storage_object_access_control")
	publicDatabaseTypes = jskit.NewSet("aws_db_instance", "aws_dms_replication_instance", "aws_rds_cluster_instance", "aws_redshift_cluster")
	// credentialArguments are the resource and module arguments that hold a credential, besides any name ending in
	// _password or _secret; provider arguments use IsSecretKey instead.
	credentialArguments = jskit.NewSet(
		"admin_password",
		"administrator_login_password",
		"api_key",
		"api_token",
		"auth_token",
		"client_secret",
		"master_password",
		"password",
		"root_password",
		"secret_key",
		"secret_string",
	)
)

var publicAccessBlockSettings = []string{
	"block_public_acls",
	"block_public_policy",
	"ignore_public_acls",
	"restrict_public_buckets",
}

var (
	azureDatabaseFirewall = jsre.MustCompile(`^azurerm_(?:mssql|sql|postgresql|postgresql_flexible_server|mysql|mysql_flexible_server|mariadb)_firewall_rule$`, "")
	credentialSuffix      = jsre.MustCompile(`_(?:password|secret)$`, "")
	portRangePattern      = jsre.MustCompile(`^(\d+)(?:-(\d+))?$`, "")
	integerText           = jsre.MustCompile(`^-?\d+$`, "")
	urlSeparator          = jsre.MustCompile(`:\/\/`, "")
)

func isCredentialArgument(name string) bool {
	return credentialArguments.Has(name) || credentialSuffix.Test(name)
}

// literalString is the string of a literal string value; ok is false where the TS returns undefined.
func literalString(value *filesci.HclValue) (text string, ok bool) {
	if value != nil && value.Kind == filesci.HclString && value.Literal {
		return value.Value, true
	}
	return "", false
}

func literalStrings(value *filesci.HclValue) []string {
	if value != nil && value.Kind == filesci.HclList {
		texts := []string{}
		for index := range value.Items {
			texts = append(texts, literalStrings(&value.Items[index])...)
		}
		return texts
	}
	if text, ok := literalString(value); ok {
		return []string{text}
	}
	return []string{}
}

func literalNumber(value *filesci.HclValue) (number float64, ok bool) {
	if value != nil && value.Kind == filesci.HclNumber {
		return value.Number, true
	}
	if text, isString := literalString(value); isString && integerText.Test(text) {
		parsed, _ := jskit.ToNumber(text)
		return parsed, true
	}
	return 0, false
}

func literalBool(value *filesci.HclValue) (flag bool, ok bool) {
	if value != nil && value.Kind == filesci.HclBool {
		return value.Bool, true
	}
	if text, isString := literalString(value); isString && (text == "true" || text == "false") {
		return text == "true", true
	}
	return false, false
}

// isLiteralBool is `literalBool(value) === expected`.
func isLiteralBool(value *filesci.HclValue, expected bool) bool {
	flag, ok := literalBool(value)
	return ok && flag == expected
}

func attribute(block *filesci.HclBlock, name string) *filesci.HclAttribute {
	found, ok := block.Attributes.Get(name)
	if !ok {
		return nil
	}
	return &found
}

// attributeValue is `attribute(block, name)?.value`.
func attributeValue(block *filesci.HclBlock, name string) *filesci.HclValue {
	found := attribute(block, name)
	if found == nil {
		return nil
	}
	return &found.Value
}

func childBlocks(block *filesci.HclBlock, blockType string) []*filesci.HclBlock {
	children := []*filesci.HclBlock{}
	for _, child := range block.Blocks {
		if child.Type == blockType {
			children = append(children, child)
		}
	}
	return children
}

func portsIn(from float64, to float64) []string {
	ports := []string{}
	for _, admin := range adminPorts {
		if float64(admin.port) >= from && float64(admin.port) <= to {
			ports = append(ports, jskit.NumberToString(float64(admin.port))+" ("+admin.name+")")
		}
	}
	return ports
}

// portRange reads "22", "1000-2000" or "*" as an inclusive port range.
func portRange(text string) (from float64, to float64, ok bool) {
	if text == "*" {
		return 0, highestPort, true
	}
	match := portRangePattern.Exec(jskit.Trim(text))
	if match == nil {
		return 0, 0, false
	}
	from, _ = jskit.ToNumber(match.Groups[1])
	if upper, matched := match.Group(2); matched {
		to, _ = jskit.ToNumber(upper)
	} else {
		to = from
	}
	return from, to, true
}

func terraformFinding(ruleID string, at *filesci.HclAttribute, message string) model.FileFinding {
	return rule.EmptyFinding().Set("ruleId", ruleID).Set("line", at.Line).Set("column", at.Column).Set("message", message)
}

func openPortFinding(at *filesci.HclAttribute, resource string, ports []string) model.FileFinding {
	finding := terraformFinding("terraform-admin-port-open-to-world", at,
		resource+" allows inbound traffic from any address to port "+strings.Join(ports, ", ")+". Restrict the source to known networks, or reach the host through a bastion, VPN or session manager.")
	finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.AdminPortOpenToAll)
	return finding
}

func hasWorldCidr(at *filesci.HclAttribute) bool {
	for _, cidr := range literalStrings(&at.Value) {
		if worldCidrs.Has(cidr) {
			return true
		}
	}
	return false
}

// awsIngressFinding: AWS ingress is an inline ingress block, an aws_security_group_rule or an
// aws_vpc_security_group_ingress_rule.
func awsIngressFinding(block *filesci.HclBlock, resource string, protocolName string, cidrNames []string) model.FileFinding {
	protocol, hasProtocol := literalString(attributeValue(block, protocolName))
	if !hasProtocol {
		number, isNumber := literalNumber(attributeValue(block, protocolName))
		if !isNumber {
			return nil
		}
		protocol = jskit.NumberToString(number)
	}
	var world *filesci.HclAttribute
	for _, name := range cidrNames {
		if at := attribute(block, name); at != nil && hasWorldCidr(at) {
			world = at
			break
		}
	}
	if world == nil {
		return nil
	}
	var ports []string
	lowered := jskit.ToLowerCase(protocol)
	if awsAllProtocols.Has(lowered) {
		ports = portsIn(0, highestPort)
	} else if awsTcpProtocols.Has(lowered) {
		from, hasFrom := literalNumber(attributeValue(block, "from_port"))
		to, hasTo := literalNumber(attributeValue(block, "to_port"))
		if !hasFrom || !hasTo {
			return nil
		}
		ports = portsIn(from, to)
	} else {
		return nil
	}
	if len(ports) == 0 {
		return nil
	}
	return openPortFinding(world, resource, ports)
}

func addPortRanges(ports *jskit.Set[string], texts []string) {
	for _, text := range texts {
		if from, to, ok := portRange(text); ok {
			for _, port := range portsIn(from, to) {
				ports.Add(port)
			}
		}
	}
}

func gcpFirewallFinding(firewall *filesci.HclBlock, resource string) model.FileFinding {
	if isLiteralBool(attributeValue(firewall, "disabled"), true) {
		return nil
	}
	if direction, ok := literalString(attributeValue(firewall, "direction")); ok && jskit.ToUpperCase(direction) != "INGRESS" {
		return nil
	}
	sources := attribute(firewall, "source_ranges")
	if sources == nil || !hasWorldCidr(sources) {
		return nil
	}
	ports := jskit.NewSet[string]()
	for _, allow := range childBlocks(firewall, "allow") {
		protocol := ""
		if text, ok := literalString(attributeValue(allow, "protocol")); ok {
			protocol = jskit.ToLowerCase(text)
		}
		if protocol != "tcp" && protocol != "all" {
			continue
		}
		portList := attribute(allow, "ports")
		if portList == nil {
			for _, port := range portsIn(0, highestPort) {
				ports.Add(port)
			}
			continue
		}
		addPortRanges(ports, literalStrings(&portList.Value))
	}
	if ports.Len() == 0 {
		return nil
	}
	return openPortFinding(sources, resource, ports.Values())
}

func azureRuleFinding(block *filesci.HclBlock, resource string) model.FileFinding {
	lower := func(name string) string {
		if text, ok := literalString(attributeValue(block, name)); ok {
			return jskit.ToLowerCase(text)
		}
		return ""
	}
	if lower("direction") != "inbound" || lower("access") != "allow" {
		return nil
	}
	if protocol := lower("protocol"); protocol != "tcp" && protocol != "*" {
		return nil
	}
	var source *filesci.HclAttribute
	for _, name := range []string{"source_address_prefix", "source_address_prefixes"} {
		at := attribute(block, name)
		if at == nil {
			continue
		}
		for _, prefix := range literalStrings(&at.Value) {
			if azureAnySource.Has(jskit.ToLowerCase(prefix)) {
				source = at
				break
			}
		}
		if source != nil {
			break
		}
	}
	if source == nil {
		return nil
	}
	ports := jskit.NewSet[string]()
	for _, name := range []string{"destination_port_range", "destination_port_ranges"} {
		addPortRanges(ports, literalStrings(attributeValue(block, name)))
	}
	if ports.Len() == 0 {
		return nil
	}
	return openPortFinding(source, resource, ports.Values())
}

func openPortFindings(resource *filesci.HclBlock, resourceType string, name string) []model.FileFinding {
	label := resourceType + "." + name
	switch resourceType {
	case "aws_security_group", "aws_default_security_group":
		findings := []model.FileFinding{}
		for _, ingress := range childBlocks(resource, "ingress") {
			findings = append(findings, awsIngressFinding(ingress, label, "protocol", []string{"cidr_blocks", "ipv6_cidr_blocks"}))
		}
		return findings
	case "aws_security_group_rule":
		if kind, ok := literalString(attributeValue(resource, "type")); ok && kind == "ingress" {
			return []model.FileFinding{awsIngressFinding(resource, label, "protocol", []string{"cidr_blocks", "ipv6_cidr_blocks"})}
		}
		return []model.FileFinding{}
	case "aws_vpc_security_group_ingress_rule":
		return []model.FileFinding{awsIngressFinding(resource, label, "ip_protocol", []string{"cidr_ipv4", "cidr_ipv6"})}
	case "google_compute_firewall":
		return []model.FileFinding{gcpFirewallFinding(resource, label)}
	case "azurerm_network_security_rule":
		return []model.FileFinding{azureRuleFinding(resource, label)}
	case "azurerm_network_security_group":
		findings := []model.FileFinding{}
		for _, securityRule := range childBlocks(resource, "security_rule") {
			findings = append(findings, azureRuleFinding(securityRule, label))
		}
		return findings
	}
	return []model.FileFinding{}
}

const defaultStorageConsequence = "anyone on the internet can read its objects"

func publicStorage(at *filesci.HclAttribute, label string, detail string, consequence string) []model.FileFinding {
	if at == nil {
		return []model.FileFinding{}
	}
	return []model.FileFinding{terraformFinding("terraform-storage-bucket-public", at,
		label+" "+detail+", so "+consequence+". Keep the bucket private and serve public files through a CDN or signed URLs.")}
}

func publicStorageFindings(resource *filesci.HclBlock, resourceType string, name string) []model.FileFinding {
	label := resourceType + "." + name
	if resourceType == "aws_s3_bucket" || resourceType == "aws_s3_bucket_acl" {
		acl := attribute(resource, "acl")
		var aclValue *filesci.HclValue
		if acl != nil {
			aclValue = &acl.Value
		}
		if value, ok := literalString(aclValue); ok && value != "" && publicAcls.Has(value) {
			return publicStorage(acl, label, `grants the "`+value+`" canned ACL`, defaultStorageConsequence)
		}
		return []model.FileFinding{}
	}
	if resourceType == "aws_s3_bucket_public_access_block" || resourceType == "aws_s3_account_public_access_block" {
		disabled := []*filesci.HclAttribute{}
		for _, setting := range publicAccessBlockSettings {
			if at := attribute(resource, setting); at != nil && isLiteralBool(&at.Value, false) {
				disabled = append(disabled, at)
			}
		}
		if len(disabled) == 0 {
			return []model.FileFinding{}
		}
		names := make([]string, 0, len(disabled))
		for _, at := range disabled {
			names = append(names, at.Name)
		}
		return publicStorage(disabled[0], label, "turns off "+strings.Join(names, ", "),
			"a public ACL or bucket policy is no longer blocked and can expose its objects")
	}
	if resourceType == "google_storage_bucket_iam_member" || resourceType == "google_storage_bucket_iam_binding" {
		membersName := "members"
		if strings.HasSuffix(resourceType, "member") {
			membersName = "member"
		}
		members := attribute(resource, membersName)
		var membersValue *filesci.HclValue
		if members != nil {
			membersValue = &members.Value
		}
		for _, value := range literalStrings(membersValue) {
			if gcsPublicMembers.Has(jskit.ToLowerCase(value)) {
				return publicStorage(members, label, "grants a role to "+value, defaultStorageConsequence)
			}
		}
		return []model.FileFinding{}
	}
	if gcsAccessControls.Has(resourceType) {
		entity := attribute(resource, "entity")
		var entityValue *filesci.HclValue
		if entity != nil {
			entityValue = &entity.Value
		}
		if value, ok := literalString(entityValue); ok && value != "" && gcsPublicMembers.Has(jskit.ToLowerCase(value)) {
			return publicStorage(entity, label, "grants access to "+value, defaultStorageConsequence)
		}
		return []model.FileFinding{}
	}
	if resourceType == "azurerm_storage_container" {
		access := attribute(resource, "container_access_type")
		var accessValue *filesci.HclValue
		if access != nil {
			accessValue = &access.Value
		}
		if value, ok := literalString(accessValue); ok && (value == "blob" || value == "container") {
			return publicStorage(access, label, `sets anonymous "`+value+`" access`, defaultStorageConsequence)
		}
		return []model.FileFinding{}
	}
	return []model.FileFinding{}
}

func publicDatabase(at *filesci.HclAttribute, label string, detail string) model.FileFinding {
	return terraformFinding("terraform-database-publicly-accessible", at,
		label+" "+detail+". Keep the database on private subnets and connect through the application network, a VPN or a bastion.")
}

// appendWorldNetworks adds a finding for each authorized network that is open to any address.
func appendWorldNetworks(findings []model.FileFinding, ipConfiguration *filesci.HclBlock, label string) []model.FileFinding {
	for _, network := range childBlocks(ipConfiguration, "authorized_networks") {
		at := attribute(network, "value")
		if at == nil {
			continue
		}
		if value, _ := literalString(&at.Value); worldCidrs.Has(value) {
			findings = append(findings, publicDatabase(at, label, "authorizes connections from any address"))
		}
	}
	return findings
}

func publicDatabaseFindings(resource *filesci.HclBlock, resourceType string, name string) []model.FileFinding {
	label := resourceType + "." + name
	if publicDatabaseTypes.Has(resourceType) {
		flag := attribute(resource, "publicly_accessible")
		if flag != nil && isLiteralBool(&flag.Value, true) {
			return []model.FileFinding{publicDatabase(flag, label, "is publicly accessible")}
		}
		return []model.FileFinding{}
	}
	if resourceType == "google_sql_database_instance" {
		findings := []model.FileFinding{}
		for _, settings := range childBlocks(resource, "settings") {
			for _, ipConfiguration := range childBlocks(settings, "ip_configuration") {
				findings = appendWorldNetworks(findings, ipConfiguration, label)
			}
		}
		return findings
	}
	if azureDatabaseFirewall.Test(resourceType) {
		start := attribute(resource, "start_ip_address")
		end, _ := literalString(attributeValue(resource, "end_ip_address"))
		if start != nil {
			if startValue, ok := literalString(&start.Value); ok && startValue == "0.0.0.0" && end == "255.255.255.255" {
				return []model.FileFinding{publicDatabase(start, label, "allows connections from every IPv4 address")}
			}
		}
		return []model.FileFinding{}
	}
	return []model.FileFinding{}
}

// allBlocks is every block of a resource, depth first, so nested block devices are included.
func allBlocks(block *filesci.HclBlock) []*filesci.HclBlock {
	blocks := []*filesci.HclBlock{block}
	for _, child := range block.Blocks {
		blocks = append(blocks, allBlocks(child)...)
	}
	return blocks
}

func encryptionFinding(at *filesci.HclAttribute, label string) model.FileFinding {
	return terraformFinding("terraform-storage-encryption-disabled", at,
		label+" sets "+at.Name+" = false, so its data is stored unencrypted at rest. Enable encryption, optionally with a customer-managed KMS key.")
}

func encryptionFindings(resource *filesci.HclBlock, resourceType string, name string) []model.FileFinding {
	if resourceType == "aws_ebs_encryption_by_default" {
		enabled := attribute(resource, "enabled")
		if enabled != nil && isLiteralBool(&enabled.Value, false) {
			return []model.FileFinding{encryptionFinding(enabled, resourceType+"."+name)}
		}
		return []model.FileFinding{}
	}
	if !strings.HasPrefix(resourceType, "aws_") {
		return []model.FileFinding{}
	}
	findings := []model.FileFinding{}
	for _, block := range allBlocks(resource) {
		for _, at := range block.Attributes.Values() {
			if encryptionSwitches.Has(at.Name) && isLiteralBool(&at.Value, false) {
				findings = append(findings, encryptionFinding(&at, resourceType+"."+name))
			}
		}
	}
	return findings
}

func credentialFindings(block *filesci.HclBlock, label string, isCredential func(name string) bool) []model.FileFinding {
	findings := []model.FileFinding{}
	for _, inner := range allBlocks(block) {
		for _, at := range inner.Attributes.Values() {
			value, ok := literalString(&at.Value)
			if !ok || !isCredential(at.Name) || urlSeparator.Test(value) || filesci.IsPlaceholderValue(value, at.Name) {
				continue
			}
			findings = append(findings, terraformFinding("terraform-hardcoded-credential", &at,
				label+" sets "+at.Name+" to a literal value ("+filesci.RedactedValueNote(value)+"). Pass it through a sensitive variable, an environment variable or a secret manager, and rotate the committed value."))
		}
	}
	return findings
}

func blockFindings(block *filesci.HclBlock) []model.FileFinding {
	labelType, name := "", ""
	if len(block.Labels) > 0 {
		labelType = block.Labels[0]
	}
	if len(block.Labels) > 1 {
		name = block.Labels[1]
	}
	if block.Type == "locals" {
		return credentialFindings(block, "locals", filesci.IsSecretKey)
	}
	if block.Type == "variable" && filesci.IsSecretKey(labelType) {
		return credentialFindings(block, `variable "`+labelType+`"`, func(argument string) bool { return argument == "default" })
	}
	if block.Type == "provider" {
		return credentialFindings(block, `provider "`+labelType+`"`, filesci.IsSecretKey)
	}
	if block.Type == "module" {
		return credentialFindings(block, `module "`+labelType+`"`, isCredentialArgument)
	}
	if block.Type != "resource" {
		return []model.FileFinding{}
	}
	findings := openPortFindings(block, labelType, name)
	findings = append(findings, publicStorageFindings(block, labelType, name)...)
	findings = append(findings, publicDatabaseFindings(block, labelType, name)...)
	findings = append(findings, encryptionFindings(block, labelType, name)...)
	return append(findings, credentialFindings(block, labelType+"."+name, isCredentialArgument)...)
}

func init() {
	rule.RegisterDirect(rule.Direct{Entry: "checkTerraform", Checker: "sec", Unit: unitID, Run: replayCheckTerraform})
}

func replayCheckTerraform(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, found := call.Files[call.Target]
	if !found {
		return nil, rule.Unsupported("the golden of %s records no text for its target %q", call.Entry, call.Target)
	}
	return CheckTerraform(text), nil
}

// CheckTerraform checks files found by a Node-side scanner (outside program jobs).
func CheckTerraform(text string) []model.FileFinding {
	findings := []model.FileFinding{}
	for _, block := range filesci.ParseHcl(text) {
		for _, finding := range blockFindings(block) {
			if finding != nil {
				findings = append(findings, finding)
			}
		}
	}
	return findings
}

func IsTerraformFile(file string) bool {
	baseName := file[strings.LastIndexAny(file, `/\`)+1:]
	// terraformName is /\.tf$/i: only the ASCII letters t and f have case variants here.
	return len(baseName) >= 3 && strings.EqualFold(baseName[len(baseName)-3:], ".tf")
}
