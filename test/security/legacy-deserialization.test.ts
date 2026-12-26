import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { runSecurityPolyglot } from '../../lib/security/polyglot-command.js';
import { checkSecurityPolyglot } from '../../lib/security/polyglot.js';
import { resolveAstGrepBinary } from '../../lib/performance/polyglot.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const nativeOnly = { skip: !(await resolveAstGrepBinary()) && 'optional ast-grep binary is absent' };

test('request reads include assigned and cast results and adjacent resource scopes', nativeOnly, async (context) => {
  const root = optedInProject(context, {
    'Handler.java': `import java.io.ObjectInputStream;
import javax.servlet.http.HttpServletRequest;
class Handler {
  String read(HttpServletRequest request) throws Exception {
    ObjectInputStream reader = new ObjectInputStream(request.getInputStream());
    String value = (String) reader.readObject();
    return value;
  }
  Object resource(HttpServletRequest request) throws Exception {
    try (ObjectInputStream reader = new ObjectInputStream(request.getInputStream())) {
      return (String) reader.readObject();
    }
  }
  Object filtered(HttpServletRequest request) throws Exception {
    try (ObjectInputStream reader = new ObjectInputStream(request.getInputStream())) {
      reader.setObjectInputFilter(filter);
      return reader.readObject();
    }
  }
}
`,
    'Handler.cs': `using Microsoft.AspNetCore.Http;
using System.Runtime.Serialization.Formatters.Binary;
class Handler {
  string Read(HttpRequest request) {
    BinaryFormatter formatter = new BinaryFormatter();
    var value = (string)formatter.Deserialize(request.Body);
    return value;
  }
  void Assign(HttpRequest request, out object value) {
    var formatter = new BinaryFormatter();
    value = formatter.Deserialize(request.Body);
  }
}
`,
  });
  const report = await checkSecurityPolyglot([root]);
  assert.deepEqual(
    report.findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['csharp-binaryformatter-request-deserialization', 6],
      ['csharp-binaryformatter-request-deserialization', 11],
      ['java-objectinputstream-request-deserialization', 6],
      ['java-objectinputstream-request-deserialization', 11],
    ],
  );
});

test('legacy deserializers are identified only at explicit server request stream uses', nativeOnly, async (context) => {
  const root = optedInProject(context, {
    'rules.json': JSON.stringify({
      rules: {
        'csharp-binaryformatter-request-deserialization': 'off',
        'java-objectinputstream-request-deserialization': 'off',
      },
    }),
    'RequestHandler.java': [
      'import java.io.ObjectInputFilter;',
      'import java.io.ObjectInputStream;',
      'import jakarta.servlet.http.HttpServletRequest;',
      'class RequestHandler {',
      '  Object handle(HttpServletRequest request) throws Exception {',
      '    ObjectInputStream reader = new ObjectInputStream(request.getInputStream());',
      '    return reader.readObject();',
      '  }',
      '  Object filtered(HttpServletRequest request) throws Exception {',
      '    ObjectInputStream reader = new ObjectInputStream(request.getInputStream());',
      '    reader.setObjectInputFilter(ObjectInputFilter.Config.createFilter("java.lang.String;!*"));',
      '    return reader.readObject();',
      '  }',
      '  Object local(byte[] fixture) throws Exception {',
      '    ObjectInputStream reader = new ObjectInputStream(new java.io.ByteArrayInputStream(fixture));',
      '    return reader.readObject();',
      '  }',
      '}',
    ].join('\n'),
    'RequestHandler.cs': [
      'using Microsoft.AspNetCore.Http;',
      'using System.Runtime.Serialization.Formatters.Binary;',
      'class RequestHandler {',
      '  object Read(HttpRequest request) {',
      '    var formatter = new BinaryFormatter();',
      '    return formatter.Deserialize(request.Body);',
      '  }',
      '  object Local(System.IO.Stream fixture) {',
      '    return new BinaryFormatter().Deserialize(fixture);',
      '  }',
      '}',
    ].join('\n'),
  });
  const report = await checkSecurityPolyglot([root]);
  assert.deepEqual(
    report.findings
      .filter(({ ruleId }) => ruleId.endsWith('request-deserialization'))
      .map(({ ruleId, line }) => [ruleId, line]),
    [
      ['csharp-binaryformatter-request-deserialization', 6],
      ['java-objectinputstream-request-deserialization', 7],
    ],
  );
  const logged = context.mock.method(console, 'log', () => {});
  // The rules are hidden by default; the fixture's config shows them at their normal level.
  const optIn = ['--loadwise-config', path.join(root, 'loadwise.config.json')];
  assert.equal(await runSecurityPolyglot([root, '--format', 'github', ...optIn]), 1);
  const annotations = logged.mock.calls.flatMap(({ arguments: parts }) => parts).join('\n');
  assert.match(annotations, /::warning [^\n]*csharp-binaryformatter-request-deserialization[^\n]*\.NET 9/);
  logged.mock.resetCalls();
  assert.equal(
    await runSecurityPolyglot([root, '--format', 'github', '--loadwise-config', path.join(root, 'rules.json')]),
    0,
  );
  const suppressed = logged.mock.calls.flatMap(({ arguments: parts }) => parts).join('\n');
  assert.doesNotMatch(suppressed, /(?:csharp-binaryformatter|java-objectinputstream)-request-deserialization/);
});

test('local types with legacy formatter or request names are excluded', nativeOnly, async (context) => {
  const root = optedInProject(context, {
    'TrustedFixture.cs': `using Microsoft.AspNetCore.Http;
using System.Runtime.Serialization.Formatters.Binary;
class TrustedFixture {
  struct BinaryFormatter {
    public object Deserialize(object sample) => sample;
  }
  object Read(HttpRequest request) {
    var formatter = new BinaryFormatter();
    return formatter.Deserialize(request.Body);
  }
}
`,
    'TrustedFixture.java': `import java.io.ObjectInputStream;
import jakarta.servlet.http.HttpServletRequest;
class TrustedFixture {
  interface HttpServletRequest {
    java.io.ByteArrayInputStream getInputStream();
  }
  Object read(HttpServletRequest fixture) throws Exception {
    ObjectInputStream reader = new ObjectInputStream(fixture.getInputStream());
    return reader.readObject();
  }
}
`,
  });
  const report = await checkSecurityPolyglot([root]);
  assert.deepEqual(
    report.findings.filter(({ ruleId }) => ruleId.endsWith('request-deserialization')),
    [],
  );
});

test('CSharp formatter and request imports apply within their own namespace chain', nativeOnly, async (context) => {
  const root = optedInProject(context, {
    'ScopedHandlers.cs': `using Microsoft.AspNetCore.Http;
namespace Framework {
  using System.Runtime.Serialization.Formatters.Binary;
  namespace Nested {
    class Handler {
      object Read(HttpRequest request) {
        var formatter = new BinaryFormatter();
        return formatter.Deserialize(request.Body);
      }
    }
  }
}
namespace Local {
  class Handler {
    class BinaryFormatter {
      public object Deserialize(object sample) => sample;
    }
    object Read(HttpRequest request) {
      var formatter = new BinaryFormatter();
      return formatter.Deserialize(request.Body);
    }
  }
}
namespace Independent {
  using Example.Formatters;
  class Handler {
    object Read(HttpRequest request) {
      var formatter = new BinaryFormatter();
      return formatter.Deserialize(request.Body);
    }
  }
}
`,
  });
  const report = await checkSecurityPolyglot([root]);
  assert.deepEqual(
    report.findings
      .filter(({ ruleId }) => ruleId === 'csharp-binaryformatter-request-deserialization')
      .map(({ line }) => line),
    [8],
  );
});
