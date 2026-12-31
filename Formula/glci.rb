class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.5.0/glci_1.5.0_darwin_amd64.tar.gz"
      sha256 "5d95d22c905d209cd02aa105940460c43af974551e69d5e82ce30dadd1559b7c"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.5.0/glci_1.5.0_darwin_arm64.tar.gz"
      sha256 "75154a87417b72b038422596c5ec04bec2885a3bc6fce7f25c3dfaf559517f6f"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.5.0/glci_1.5.0_linux_amd64.tar.gz"
      sha256 "f8f48a12aab688419fc707b2946dbadd5d52a9aa4ee6f2db2314972cc6b71be5"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.5.0/glci_1.5.0_linux_arm64.tar.gz"
      sha256 "4c267cae1de6451770b98d74f72e437b8da590c0c6e087afed5253f4951c0d2e"
    end
  end

  def install
    bin.install "glci"
  end

  test do
    (testpath/".gitlab-ci.yml").write "job: {script: [\"true\"]}\n"
    assert_match "\"version\":\"#{version}\"", shell_output("#{bin}/glci lint --output json")
  end
end
