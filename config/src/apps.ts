/// <reference path="../config.d.ts" />

import binaryApps from "./binaryApps.json";
import nodeApps from "./nodeApps.json";
import uvApps from "./uvApps.json";

interface AppStateBinary {
  binaries: BinManager.MapOfBinaries;
  configHash: string;
}

const semverLockFile =
  "br:G6QBABwHdiz4goGDjYmgyaWDefWlQjyMqBuABnFBm1sKIIPn1OcU/YimwluUyMHkOrdmscL28SNNFKwIjp3FdexE2wyHAtN1xJA9pLWcAILwv4saadJQ/w/a4ntH5g6QZSxApAiEIOxAMc0kw0+H0HrgYCcQWGI6Q05BZ7MW03AydnxZKqfqgKSP3BTvosKns5zS9D96lHeG2kfmBbptedfrXdpbuWgHURCnu5CH3bZBqsW38GGySC8HY23MyfYunnnP//sXBWfrLILBry1Vb6qm44W3i3Nyd6fWzJuu/NV6k/b7NZKevayzLKlNJzro8xy6V/uEE91Rc3Tn4x26NyoQwKsR";

export const mapOfApps: BinManager.MapOfApps = {
  echo: {
    shell: {
      args: ["echo", `"Hello from shell"`],
      name: "echo",
    },
  },
  govulncheck: {
    // https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck
    go: {
      lockFile:
        "br:G04FQBwHbuzETnD8ym4qr3p9p/a1DnhQiFFwTNxBdzy41GHpC5HBm5xDOJCI/sFzhd9TL9BA+iSBBrYt1bMOTxOHR5ZuDHHJ/e9R/uCVwI4v9mCZ17cKbWsHA5n/BX/BCu2Id5J7Z5rw6iEevaVCC8rlYs0V61G+2/B3mn7Hdxi2AzAx7ZbZfINZBSMZdS4gDGEu/557y3SzZ7r6dgN8BUHiHwiWYknyjSMonk7oguFYWipAqHNKhmZXiDalJN4J4nVPv+BD89o/IHzVxMe6wktJiHk+OIf0eEuD09zWMBbNLsD844syi+zewhNeqv0vv6BWilXofYCVvPK6WesiaIDBRAjAfmty11d6MLY/XtiAY4pRwKJpP5zgGaE7J6wYTOcGBOWEQ/vMYwcBCluO6OKgqnDKKJdWlCurj9tiZf1+Rj28K+fTyQX3ehSuwGIHORhGxzqBxIDEoZbTmBWEcW69tIl7HJ37gCXMqsBPdeagz57JgmbTUtk4ZplWnoeVcIqTe29JHUdNe8JmrTq3rB3rGvwIe2j+uI7Skl/0SKRT+wPyPbnIyhk69nq4ujOFKkyz9Vhnf1o4dJM8LtdzM244NlLGOB2As1FZTE5wkszo2kM6OQc4slGf3oMvgd72m64Ia6q6rj9ejXtt6j/qlpbqzN9rjM7aL5NJohef3ceBVYP55fjixnef4QSqu6/8aMgeF6yXD7LsdJ6qGQM2MRe/JY0oQj3AK282jks4mqOkw0JxupVx2M08vTnHeQtqQICTQlNUsQmIR/cZZAnTYB+mGnc2Jb/qq8O6sHLI4j8iMRHMD4CRgqDgmuHScH5wEatzx7zQiZd+jpxiE1cw5HEh2DrhEOlyKgsqx92GHq5T3h58uA8D",
      packageName: "golang.org/x/vuln/cmd/govulncheck",
      version: "v1.11.0",
    },
  },
  ktlint: {
    jvm: {
      jarHash: "sha256:863fb449dff3d682a28eef9d00efec86e7da80228a413a11d235eda7472478e5",
      jarUrl: "https://github.com/ktlint/ktlint/releases/download/2.0.0/ktlint",
      version: "2.0.0",
    },
  },
  pycowsay: {
    // https://pypi.org/project/pycowsay/
    uv: {
      lockFile:
        "br:G30EIDwUb4yS8oWGbOzqDLeyCB09JSK7IfyBSWpoXqkeMieFvP4cpAZRYNnaCiBdcwtkL3vS4B5OS/nqxQ5Uv5CnzgFJ5e9UYOlqBREYHCU3N3BOgyXLxKst+10Wbccf+GDnawoeE/iEt7lmW82+PpIELmX2QJUhrgEE9jyHiqRl0h9z/vgU8sgn0pYzMD6WGjoSJ6RNtmQkK3MAPFLgFdzlt7CPN7bxQhkMgugXzKBCikViMP6fTppRCmC23zaBPQ3RBipUQqY+kN72x8etfEMIeCSRIzNJKH5qinlaSH9E3TYFBwoXC/EzUbe6UB6XqxSZX6d6uMaci4pkArwKseAK7vVkSFGiTTIH/Fc+aMdxMc2lTCvAWL4yFNKx6/IzOYA2z7rNqNH2SZGxfeJxjS3INfnoi/ZF1z9SVeUC4ufOoianBsOkawozBxH1MmvSvoKF6gXj6kDDtSSLHIvShfLhkxHWjBWVWDPgDl0mYXWcJmoscVwuQf0wdRSiwsj5H4w0O5ED4jOBpjyQ1O4pkFp6qVogsyLZuDU9dJRDwmxdNJabuNm0BQQ0UTPUmKtTZfOp60QeZPe3cclcwHq3BMQHwoH+im7xW/E08jdElMHlKsGCkXpkUiyMmRiPhxQy8JCIZaggnjYzCc3ORHIUWsvQXtoqY5JMBKr9BnWUju9DPozlEST4POiW15j9nTbw9IweZrZaAGUmsVIVaz0mK5GLRy+J7Ql9bOmEEUrRlgoKAasSAQonA9MNAg==",
      packageName: uvApps.pycowsay.packageName,
      version: uvApps.pycowsay.version,
    },
  },
  "semver-bun": {
    bun: {
      binPath: "node_modules/semver/bin/semver.js",
      lockFile: semverLockFile,
      packageName: nodeApps.semver.packageName,
      version: nodeApps.semver.version,
    },
    // https://www.npmjs.com/package/semver
    description: nodeApps.semver.description,
  },
  "semver-node": {
    // https://www.npmjs.com/package/semver
    description: nodeApps.semver.description,
    node: {
      binPath: "node_modules/.bin/semver",
      lockFile: semverLockFile,
      packageName: nodeApps.semver.packageName,
      version: nodeApps.semver.version,
    },
  },
  task: {
    binary: {
      binaries: binaryApps.binaries.task.binaries as unknown as Record<string, AppStateBinary>,
      version: binaryApps.apps.task.tag,
    },
  },
};
