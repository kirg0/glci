class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.4.0/glci_1.4.0_darwin_amd64.tar.gz"
      sha256 "c1c599ca007fb5ce55c0d11e5f1cf5a1eee6a6a0a85b2a0b0808ed716d7a3c14"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.4.0/glci_1.4.0_darwin_arm64.tar.gz"
      sha256 "5c859e1d557b7b9f7a7e5c56f3bed5f2e28ee7131f23a6abbbdb594e86eb71c5"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.4.0/glci_1.4.0_linux_amd64.tar.gz"
      sha256 "0ef48d37529b0a34f45c0ad79e5aec8872e0b28decc24df28ddb3b8e11a37efb"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.4.0/glci_1.4.0_linux_arm64.tar.gz"
      sha256 "5425f922ac7c83569d2896bf42a1678550dc3ed1733b85d034584a74533d2e31"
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
