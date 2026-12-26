class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.3.0/glci_1.3.0_darwin_amd64.tar.gz"
      sha256 "622991e8c7371abab921592bddd3f5c8f8d308f3ce8b8061b5a88f80869a823a"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.3.0/glci_1.3.0_darwin_arm64.tar.gz"
      sha256 "5c18c3f99b5e5fc30af4d8982900ff60ca61333c8cf4eb679cfb824e516a3693"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.3.0/glci_1.3.0_linux_amd64.tar.gz"
      sha256 "0f1e30e3130967f435bf17b249e6e8893ed2eb8e9b2cd7bf5c279418bdc116be"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.3.0/glci_1.3.0_linux_arm64.tar.gz"
      sha256 "c495e94eeddd950c2026f76be014d3ccd66ef810fdcd2a439a52da3be314ed04"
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
