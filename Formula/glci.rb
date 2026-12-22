class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.2.0/glci_1.2.0_darwin_amd64.tar.gz"
      sha256 "03e8b4d5f27bf21a1b75a9c9c28c3f0fe0e24a76f5a1361cb670a2ebc5acd372"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.2.0/glci_1.2.0_darwin_arm64.tar.gz"
      sha256 "f392876554f295713c092e22e445d418730c2d4c9ee30a9a015db115538de566"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.2.0/glci_1.2.0_linux_amd64.tar.gz"
      sha256 "ec11fe5f4fb356eb7c2e4d5474639be63efc56e68661076c78eb0a5e6cc8df6f"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.2.0/glci_1.2.0_linux_arm64.tar.gz"
      sha256 "d69fe44920934cea4bd37433aa3ef3ee924038d80b6a3f3de82e9fcb4ec88608"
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
