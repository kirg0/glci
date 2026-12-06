class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  version "1.0.0"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.0.0/glci_1.0.0_darwin_amd64.tar.gz"
      sha256 "440badd40aa221282240a464850b55d3dd2ac38156cf9018bccff3782fcbf6a6"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.0.0/glci_1.0.0_darwin_arm64.tar.gz"
      sha256 "f27a1639d6b706ff34bd3ec3f5e687b60214bf5f36a93814459357b584d5ce2d"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.0.0/glci_1.0.0_linux_amd64.tar.gz"
      sha256 "d9e104455283790db8684239ef141e838b97d704554be9812ab3df9df6270342"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.0.0/glci_1.0.0_linux_arm64.tar.gz"
      sha256 "8eb0cd34a06d2ecf680b92df972783347d3e1f18b44d07e3a99e0eecd76a160c"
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
