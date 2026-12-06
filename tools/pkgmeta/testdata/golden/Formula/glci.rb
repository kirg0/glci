class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  version "1.2.3"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.2.3/glci_1.2.3_darwin_amd64.tar.gz"
      sha256 "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.2.3/glci_1.2.3_darwin_arm64.tar.gz"
      sha256 "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.2.3/glci_1.2.3_linux_amd64.tar.gz"
      sha256 "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.2.3/glci_1.2.3_linux_arm64.tar.gz"
      sha256 "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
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
