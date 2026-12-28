package filesindex

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Groovy interpolates a double-quoted step before the shell runs it, so only those strings can inject.
func TestCheckJenkinsfileReportsWhatGroovyInterpolates(t *testing.T) {
	for _, test := range []struct {
		name    string
		lines   []string
		want    []string
		mention string // in the first message
	}{
		{"untrusted GString values", []string{
			`pipeline {`,
			`  agent any`,
			`  stages {`,
			`    stage('Build') {`,
			`      steps {`,
			`        sh "git checkout ${env.BRANCH_NAME}"`,
			`        sh(script: "echo $CHANGE_TITLE", label: "title")`,
			`        bat "deploy.cmd ${params.TARGET}"`,
			`        sh """`,
			`          echo building`,
			`          ./notify.sh "${env.CHANGE_BRANCH}"`,
			`        """`,
			`        powershell(returnStdout: true, script: "Write-Output ${params['NOTE']}")`,
			`        sh script: "git tag ${TAG_NAME}"`,
			`      }`,
			`    }`,
			`  }`,
			`}`,
		}, []string{"jenkinsfile-script-injection:6", "jenkinsfile-script-injection:7", "jenkinsfile-script-injection:8", "jenkinsfile-script-injection:11", "jenkinsfile-script-injection:13", "jenkinsfile-script-injection:14"}, "env.BRANCH_NAME"},
		{"safe steps", []string{
			`pipeline {`,
			`  parameters {`,
			`    booleanParam(name: 'DRY_RUN', defaultValue: true)`,
			`    choice(choices: ['dev', 'prod'], name: 'ENVIRONMENT')`,
			`    string(name: 'VERSION')`,
			`  }`,
			`  stages {`,
			`    stage('Build') {`,
			`      steps {`,
			`        sh 'git checkout "$BRANCH_NAME"'`,
			`        sh '''`,
			`          echo "${CHANGE_TITLE}"`,
			`        '''`,
			`        sh "git checkout \${BRANCH_NAME}"`,
			`        sh(label: "Deploy ${params.VERSION}", script: './deploy.sh "$VERSION"')`,
			`        sh "make build NUMBER=${env.BUILD_NUMBER} COMMIT=${GIT_COMMIT}"`,
			`        sh "./deploy.sh --dry-run=${params.DRY_RUN} --env=${params.ENVIRONMENT}"`,
			`        sh "echo ${env.BRANCH_NAME == 'main' ? 'release' : 'snapshot'}"`,
			`        echo "Building ${env.BRANCH_NAME}"`,
			`        // sh "git checkout ${env.BRANCH_NAME}"`,
			`        script { def sh = "x ${params.VERSION}" }`,
			`      }`,
			`    }`,
			`  }`,
			`}`,
		}, []string{}, ""},
		{"withCredentials", []string{
			`node {`,
			`  withCredentials([usernamePassword(credentialsId: 'repo', usernameVariable: 'USER', passwordVariable: 'PASS'),`,
			`                   string(credentialsId: 'token', variable: 'TOKEN'),`,
			`                   file(credentialsId: 'kubeconfig', variable: 'KUBECONFIG')]) {`,
			`    sh "curl -u ${USER}:${PASS} https://repo.example.com"`,
			`    sh "curl -H 'Authorization: Bearer $TOKEN' https://api.example.com"`,
			`    sh "kubectl --kubeconfig ${KUBECONFIG} get pods"`,
			`    sh 'curl -u $USER:$PASS https://repo.example.com'`,
			`    sh "echo token length ${TOKEN.length()}"`,
			`  }`,
			`  sh "echo ${PASS}"`,
			`}`,
		}, []string{"jenkinsfile-credential-interpolation:5", "jenkinsfile-credential-interpolation:6"}, "credential PASS"},
		{"triple quoted variable", []string{
			`withCredentials([string(credentialsId: "id", variable: """MY_TOKEN""")]) {`,
			`  sh "deploy $MY_TOKEN"`,
			`}`,
			`sh "deploy $MY_TOKEN"`,
		}, []string{"jenkinsfile-credential-interpolation:2"}, ""},
		{"quoted comparisons", []string{
			`withCredentials([string(credentialsId: 'id', variable: 'TOKEN')]) {`,
			`  sh "echo ${'arg==' + params.VALUE}"`,
			`  sh "echo ${'arg==' + TOKEN}"`,
			`  sh "echo ${'arg=' + (params.MODE == 'custom' ? params.VALUE : 'fixed')}"`,
			`  sh "echo ${'arg=' + (params.MODE == 'custom' ? TOKEN : 'fixed')}"`,
			`  sh "echo ${'arg=' + (params.MODE == 'custom' ? 'one' : 'two')}"`,
			`  sh "echo ${'TOKEN'} ${'params.VALUE'}"`,
			`}`,
		}, []string{"jenkinsfile-script-injection:2", "jenkinsfile-credential-interpolation:3", "jenkinsfile-script-injection:4", "jenkinsfile-credential-interpolation:5"}, ""},
		{"ternary results", []string{
			`node {`,
			`  withCredentials([string(credentialsId: 'token', variable: 'TOKEN')]) {`,
			`    sh "deploy.sh ${params.DEPLOY ? params.TARGET : 'none'}"`,
			`    sh "git checkout ${env.CHANGE_ID ? env.CHANGE_BRANCH : 'main'}"`,
			`    sh "echo ${ready ? 'go' : (params.FORCE ? 'force' : params.NOTE)}"`,
			`    sh "echo ${a ? 'x' : b ? 'y' : env.BRANCH_NAME}"`,
			`    sh "curl -H 'Auth: ${TOKEN ? TOKEN : ''}' https://api.example.com"`,
			`    sh "echo ${params.TARGET ? 'set' : 'unset'} ${env.BRANCH_NAME == 'main' ? "r:${BUILD_ID}" : 'x'}"`,
			`    sh "echo ${TOKEN ? 'with token' : 'without token'} ${params.MODE ?: 'dev'}"`,
			`    sh "echo ${params.TARGET?.trim() ? 'a:b' : 'c'} ${(params.X ? params.Y : 'z')}"`,
			`  }`,
			`}`,
		}, []string{"jenkinsfile-script-injection:3", "jenkinsfile-script-injection:4", "jenkinsfile-script-injection:5", "jenkinsfile-script-injection:6", "jenkinsfile-credential-interpolation:7", "jenkinsfile-script-injection:9", "jenkinsfile-script-injection:10"}, "params.TARGET"},
		{"declarative environment", []string{
			`pipeline {`,
			`  stages {`,
			`    stage('Publish') {`,
			`      environment {`,
			`        NPM = credentials('npm-token')`,
			`        REGISTRY = credentials('registry-login')`,
			`      }`,
			`      steps {`,
			`        sh "npm publish --token ${NPM}"`,
			`        sh "docker login -p $REGISTRY_PSW -u $REGISTRY_USR"`,
			`        sh 'npm publish --token $NPM'`,
			`      }`,
			`    }`,
			`    stage('Other') {`,
			`      steps { sh "echo ${NPM}" }`,
			`    }`,
			`  }`,
			`}`,
		}, []string{"jenkinsfile-credential-interpolation:9", "jenkinsfile-credential-interpolation:10"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			findings := CheckJenkinsfile(strings.Join(test.lines, "\n"))
			got := []string{}
			for _, finding := range findings {
				got = append(got, fmt.Sprintf("%s:%d", finding.RuleID(), finding.Line()))
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
			if test.mention != "" {
				message, _ := findings[0].Get("message")
				if !strings.Contains(fmt.Sprint(message), test.mention) {
					t.Errorf("message %q does not mention %q", message, test.mention)
				}
			}
		})
	}
}
