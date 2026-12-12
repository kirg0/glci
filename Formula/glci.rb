class Glci < Formula
  desc "Validate and run GitLab CI/CD pipelines locally"
  homepage "https://github.com/kirg0/glci"
  license "Apache-2.0"

  on_macos do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.1.1/glci_1.1.1_darwin_amd64.tar.gz"
      sha256 "6b59f3fadf3893647903755a646e7e9dbf12b443b1ed41747d50adba97f0e4e6"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.1.1/glci_1.1.1_darwin_arm64.tar.gz"
      sha256 "26a8d258704a6e6a26db13ce877ac4512a43143ad46b9b0f7636e42283e42583"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/kirg0/glci/releases/download/v1.1.1/glci_1.1.1_linux_amd64.tar.gz"
      sha256 "a6559ec3e7bbc5f6d0f83aae7b4c29cdfd3e7114bcf0ad4512ef62848a59ebc5"
    end
    on_arm do
      url "https://github.com/kirg0/glci/releases/download/v1.1.1/glci_1.1.1_linux_arm64.tar.gz"
      sha256 "7aa50e3448d68e149deb30fa9dda3be60f0460fbd77ec15a0bea54a9bb48c5be"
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
