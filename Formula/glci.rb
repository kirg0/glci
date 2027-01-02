class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.6.0/glci_1.6.0_darwin_amd64.tar.gz"
      sha256 "f319db075c156e7e1a837408ce31cdae92fe4e69864ef55fddec8a97ebda5848"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.6.0/glci_1.6.0_darwin_arm64.tar.gz"
      sha256 "de31c4251185c55d02389efb0ddf24badfb125a895cc2bb0a51bda8bea937469"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.6.0/glci_1.6.0_linux_amd64.tar.gz"
      sha256 "15cd98665d5fd0c48062610221ee9ef7b7e6cf4238c3cffa0523f10a1c9ff3cb"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.6.0/glci_1.6.0_linux_arm64.tar.gz"
      sha256 "453e8fca1a25f5e271d1eec29cd89fb7f329bad154ad454e10f87b83f4522177"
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
